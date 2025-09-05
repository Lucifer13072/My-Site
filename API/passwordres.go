package api


import (
    "crypto/rand"
    "database/sql"
    "errors"
    "fmt"
    "gopkg.in/gomail.v2"
    "math/big"
    "time"
    "golang.org/x/crypto/bcrypt"   
    "crypto/tls"// <— для хеширования
)

var (
    ErrEmailNotFound = errors.New("такой e‑mail не зарегистрирован")
    ErrInvalidInput = errors.New("некорректные данные")
)


// RequestPasswordReset генерит токен и отсылает письмо
func RequestPasswordReset(email string) error {
    if email == "" {
        return ErrInvalidInput
    }

    db := InitDB()
    defer db.Close()

    var userID int
    err := db.QueryRow("SELECT id FROM users WHERE email = ?", email).Scan(&userID)
    if err == sql.ErrNoRows {
        return ErrEmailNotFound
    } else if err != nil {
        return err
    }

    token := genToken(48)
    expires := time.Now().Add(1 * time.Hour) // живёт час

    _, err = db.Exec(
        "UPDATE users SET reset_token=?, reset_expires_at=? WHERE id=?",
        token, expires, userID,
    )
    if err != nil {
        return fmt.Errorf("не смог сохранить reset-токен: %w", err)
    }

    if err := sendResetMail(email, token); err != nil {
        return fmt.Errorf("не смог отправить письмо: %w", err)
    }

    return nil
}

func sendResetMail(to, token string) error {
    m := gomail.NewMessage()
    m.SetHeader("From", "no-reply@tytyber.ru")
    m.SetHeader("To", to)
    m.SetHeader("Subject", "Сброс пароля на Tytyber KRP")
    link := fmt.Sprintf("https://tytyber.ru/reset-password?token=%s", token)
    m.SetBody("text/html", fmt.Sprintf(`
        <p>Привет!\n\n</p>
        <p>Чтобы сменить пароль, перейди по ссылке (действует 1 час):</p>
        <a href="%s">%s</a>`, link, link),
    )

    dialer := gomail.NewDialer("at2823743.fvds.ru", 587, "no-reply@tytyber.ru", "Tytyber13112007")
    dialer.TLSConfig = &tls.Config{
        InsecureSkipVerify: true, // ⚠️ Временно! НЕ в прод
    }
    err := dialer.DialAndSend(m)
    if err != nil {
        fmt.Println("Ошибка SMTP:", err)
    } else {
        fmt.Println("Письмо ушло успешно!")
    }
    return dialer.DialAndSend(m)
}

// genToken: как раньше, но длина 48
func genToken(length int) string {
    const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
    b := make([]byte, length)
    for i := range b {
        n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(letters))))
        b[i] = letters[n.Int64()]
    }
    return string(b)
}

func ResetPassword(token, newPassword string) error {
    if token == "" || newPassword == "" {
        return ErrInvalidInput
    }

    db := InitDB()
    defer db.Close()

    var (
        userID  int
        expires time.Time
    )
    err := db.QueryRow(
        "SELECT id, reset_expires_at FROM users WHERE reset_token = ?",
        token,
    ).Scan(&userID, &expires)
    if err == sql.ErrNoRows {
        return errors.New("некорректный токен")
    } else if err != nil {
        return err
    }

    if time.Now().After(expires) {
        return errors.New("срок действия ссылки истёк")
    }

    hashed, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
    if err != nil {
        return err
    }

    _, err = db.Exec(
        `UPDATE users 
           SET password=?, reset_token=NULL, reset_expires_at=NULL 
         WHERE id=?`,
        hashed, userID,
    )
    if err != nil {
        return fmt.Errorf("не смог обновить пароль: %w", err)
    }

    return nil
}