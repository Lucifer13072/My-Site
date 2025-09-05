package api

import (
    "bytes"
    "crypto/hmac"
    "crypto/sha256"
    "encoding/base64"
    "encoding/json"
    "fmt"
    "html/template"
    "io/ioutil"
    "log"
    "net/http"
    "strconv"
    "strings"
    
    "github.com/google/uuid"
    "github.com/gorilla/sessions"
)

// ——————————————————————————————————————————————————
// Конфиг / глобальные переменные
// ——————————————————————————————————————————————————

var (
    yooShopID        = "1085710"
    yooAPISecret     = "live_wGdaLAa5U1DOx508ljMbEJpAcu9gQWNoiWU7Iz9M72s"
    // СЕКРЕТ ДЛЯ ПРОВЕРКИ HMAC вебхуков (берётся в кабинете мерчанта)
     yooWebhookSecret = yooAPISecret

    // Куда юзер попадает после оплаты (редирект из ЮKассы)
    frontendReturnURL = "https://tytyber.ru/profile"
    // Куда ЮKасса шлёт POST-notifications
    callbackURL       = "https://tytyber.ru/yookassa/callback"

    tpl = template.Must(template.ParseFiles(
        "Main/front/index.html",
        "Main/Admin/front/admin.html",
        "Main/front/reg.html",
        "Main/front/auth.html",
        "Main/front/profile.html",
    ))
    store = sessions.NewCookieStore([]byte("super-secret-key"))
)

// ——————————————————————————————————————————————————
// CreatePayment создаёт платёж в YooKassa
// ——————————————————————————————————————————————————

type YooCallback struct {
    Type  string `json:"type"`  // "notification"
    Event string `json:"event"` // "payment.succeeded"
    Object struct {
        ID       string            `json:"id"`
        Status   string            `json:"status"`
        Amount   Amount            `json:"amount"`
        Metadata map[string]string `json:"metadata"`
    } `json:"object"`
}

type Amount struct {
    Value    string `json:"value"`
    Currency string `json:"currency"`
}

type Confirmation struct {
    Type      string `json:"type"`
    ReturnURL string `json:"return_url"`
}

type PaymentRequest struct {
    Amount       Amount            `json:"amount"`
    Confirmation Confirmation      `json:"confirmation"`
    Capture      bool              `json:"capture"`
    Description  string            `json:"description"`
    Metadata     map[string]string `json:"metadata,omitempty"`
    Receipt      *Receipt          `json:"receipt,omitempty"` // ← вот это
}

type PaymentResponse struct {
    ID           string `json:"id"`
    Confirmation struct {
        ConfirmationURL string `json:"confirmation_url"`
    } `json:"confirmation"`
}

type Receipt struct {
    Customer       EmailCustomer  `json:"customer"`
    Items          []ReceiptItem  `json:"items"`
    TaxSystemCode  int            `json:"tax_system_code"`
}

type EmailCustomer struct {
    Email string `json:"email"`
}

type ReceiptItem struct {
    Description string `json:"description"`
    Quantity    string `json:"quantity"`
    Amount      Amount `json:"amount"`
    VATCode     int    `json:"vat_code"`
}

func CreatePayment(amount float64, returnURL, userID, userEmail string) (string, string, error) {
    payload := PaymentRequest{
    Amount: Amount{
        Value:    fmt.Sprintf("%.2f", amount),
        Currency: "RUB",
    },
    Confirmation: Confirmation{
        Type:      "redirect",
        ReturnURL: returnURL, // куда пользователь вернётся после оплаты
    },
    Capture:     true,
    Description: "Пополнение баланса",
    Metadata:    map[string]string{
        "user_id": userID,
    },
    Receipt: &Receipt{
        Customer: EmailCustomer{
            Email: userEmail, // передаётся аргументом в функцию!
        },
        Items: []ReceiptItem{
            {
                Description: "Пополнение баланса",
                Quantity:    "1",
                Amount: Amount{
                    Value:    fmt.Sprintf("%.2f", amount),
                    Currency: "RUB",
                },
                VATCode: 4, // без НДС (если ты не на ОСНО)
            },
        },
        TaxSystemCode: 2, // УСН Доход (подбирается под твою систему)
    },
}

    data, err := json.Marshal(payload)
    if err != nil {
        return "", "", fmt.Errorf("marshal request: %w", err)
    }

    req, err := http.NewRequest("POST", "https://api.yookassa.ru/v3/payments", bytes.NewBuffer(data))
    if err != nil {
        return "", "", fmt.Errorf("new request: %w", err)
    }
    req.Header.Set("Content-Type", "application/json")
    req.SetBasicAuth(yooShopID, yooAPISecret)
    req.Header.Set("Idempotence-Key", uuid.New().String())

    resp, err := http.DefaultClient.Do(req)
    if err != nil {
        return "", "", fmt.Errorf("do request: %w", err)
    }
    defer resp.Body.Close()

    body, _ := ioutil.ReadAll(resp.Body)
    if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
        return "", "", fmt.Errorf("YooKassa API error: %s", string(body))
    }

    var res PaymentResponse
    if err := json.Unmarshal(body, &res); err != nil {
        return "", "", fmt.Errorf("unmarshal response: %w", err)
    }

    return res.ID, res.Confirmation.ConfirmationURL, nil
}

// ——————————————————————————————————————————————————
// verifySignature — проверка HMAC для вебхуков
// ——————————————————————————————————————————————————

func verifySignature(body []byte, sigHeader, secret string) bool {
    // Если пришёл старый заголовок — ок, иначе читаем "Signature"
    if sigHeader == "" {
        // r.Header.Get("Signature") надо пробросить в этот вызов
        return false
    }
    // Извлечём последний элемент (base64-подпись)
    parts := strings.Fields(sigHeader)
    sigB64 := parts[len(parts)-1]

    mac := hmac.New(sha256.New, []byte(secret))
    mac.Write(body)
    expected := mac.Sum(nil)

    recv, err := base64.StdEncoding.DecodeString(sigB64)
    if err != nil {
        log.Printf("Invalid signature header (%s): %v", sigB64, err)
        return false
    }
    log.Printf("Got signature: %s", sigB64)
    log.Printf("Expected HMAC(Base64): %s", base64.StdEncoding.EncodeToString(expected))

    return hmac.Equal(expected, recv)
}

// ——————————————————————————————————————————————————
// YooKassaCallbackHandler — коллбэк от YooKassa (POST webhook)
// ——————————————————————————————————————————————————

func YooKassaCallbackHandler(w http.ResponseWriter, r *http.Request) {
    // 0) Защита через секретный токен в URL (?token=...)
    const expectedToken = "tytyber2025SECRET" // Задай сам!
    token := r.URL.Query().Get("token")
    if token != expectedToken {
        http.Error(w, "Доступ запрещён", http.StatusForbidden)
        return
    }

    // 1) Читаем тело
    raw, err := ioutil.ReadAll(r.Body)
    if err != nil {
        http.Error(w, "Не удалось прочитать тело", http.StatusInternalServerError)
        return
    }
    log.Println("===== NEW CALLBACK =====")
    log.Printf("Body: %s\n", string(raw))
    r.Body = ioutil.NopCloser(bytes.NewBuffer(raw)) // восстанавливаем тело

    // 2) Парсим JSON
    var cb YooCallback
    if err := json.NewDecoder(r.Body).Decode(&cb); err != nil {
        log.Printf("Ошибка JSON: %v", err)
        http.Error(w, "Некорректный JSON", http.StatusBadRequest)
        return
    }

    // 3) Проверка типа события
    if cb.Type != "notification" || cb.Event != "payment.succeeded" {
        log.Printf("Пропускаем callback: type=%s event=%s", cb.Type, cb.Event)
        w.WriteHeader(http.StatusOK)
        return
    }

    // 4) Получаем user_id
    uidStr, ok := cb.Object.Metadata["user_id"]
    if !ok {
        http.Error(w, "Нет metadata.user_id", http.StatusBadRequest)
        return
    }
    uid, err := strconv.Atoi(uidStr)
    if err != nil {
        http.Error(w, "Некорректный user_id", http.StatusBadRequest)
        return
    }

    // 5) Лог
    log.Printf("add moeny %s for user_id=%d amount=%s amount=%s",
        cb.Object.ID, uid, cb.Object.Status, cb.Object.Amount.Value)

    // 6) Работа с БД
    db := InitDB()
    defer db.Close()

    pid := cb.Object.ID
    status := cb.Object.Status
    amount, _ := strconv.ParseFloat(cb.Object.Amount.Value, 64)

    if status == "succeeded" {
        tx, err := db.Begin()
        if err != nil {
            http.Error(w, "Ошибка транзакции", http.StatusInternalServerError)
            return
        }

        _, err = tx.Exec("UPDATE users SET money = money + ? WHERE id = ?", amount, uid)
        if err != nil {
            tx.Rollback()
            http.Error(w, "Ошибка пополнения", http.StatusInternalServerError)
            return
        }

        _, err = tx.Exec("UPDATE payments SET status = 'succeeded' WHERE payment_id = ?", pid)
        if err != nil {
            tx.Rollback()
            http.Error(w, "Ошибка обновления статуса", http.StatusInternalServerError)
            return
        }

        if err := tx.Commit(); err != nil {
            http.Error(w, "Ошибка фиксации транзакции", http.StatusInternalServerError)
            return
        }

    } else {
        if _, err := db.Exec("UPDATE payments SET status = ? WHERE payment_id = ?", status, pid); err != nil {
            log.Printf("Ошибка обновления статуса %s: %v", status, err)
        }
    }

    w.WriteHeader(http.StatusOK)
}

// ——————————————————————————————————————————————————
// TopUpHandler — форма профиля и создание платежа
// ——————————————————————————————————————————————————

func TopUpHandler(w http.ResponseWriter, r *http.Request) {
    switch r.Method {
    case http.MethodGet:
        if err := tpl.ExecuteTemplate(w, "profile.html", nil); err != nil {
            http.Error(w, "Ошибка отображения формы", http.StatusInternalServerError)
        }

    case http.MethodPost:
        session, err := store.Get(r, "session")
        if err != nil {
            http.Error(w, "Ошибка сессии", http.StatusInternalServerError)
            return
        }
        username, ok := session.Values["username"].(string)
        if !ok || username == "" {
            http.Redirect(w, r, "/auth", http.StatusSeeOther)
            return
        }

        amountStr := r.FormValue("amount")
        amount, err := strconv.ParseFloat(amountStr, 64)
        if err != nil || amount <= 0 {
            http.Error(w, "Некорректная сумма", http.StatusBadRequest)
            return
        }

        db := InitDB()
        defer db.Close()
        

        var userID int
        var email string
        err = db.QueryRow("SELECT id, email FROM users WHERE name = ?", username).Scan(&userID, &email)
        if err != nil {
            http.Error(w, "Пользователь не найден", http.StatusNotFound)
            return
        }

        // **здесь** передаём frontendReturnURL
        pid, confirmURL, err := CreatePayment(amount, frontendReturnURL, strconv.Itoa(userID), email)
        if err != nil {
            log.Printf("CreatePayment error: %v", err)
            http.Error(w, "Ошибка оплаты: "+err.Error(), http.StatusInternalServerError)
            return
        }

        if _, err := db.Exec(
            "INSERT INTO payments (user_id, payment_id, amount, status) VALUES (?, ?, ?, ?)",
            userID, pid, amount, "pending",
        ); err != nil {
            http.Error(w, "Ошибка записи платежа", http.StatusInternalServerError)
            return
        }

        http.Redirect(w, r, confirmURL, http.StatusSeeOther)

    default:
        http.Error(w, "Метод не поддерживается", http.StatusMethodNotAllowed)
    }
}

