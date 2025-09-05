package main

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"golang.org/x/crypto/bcrypt"
	"gopkg.in/gomail.v2"
	"math/big"
	"time"
	"tytyber.ru/API"
)

var (
	ErrUserExists   = errors.New("пользователь уже существует")
	ErrInvalidInput = errors.New("некорректные данные")
)

func RegisterUser(name, password, mail string) error {
	if name == "" || password == "" {
		return ErrInvalidInput
	}

	db := api.InitDB()
	defer db.Close()

	var exists int
	err := db.QueryRow("SELECT COUNT(*) FROM users WHERE name = ?", name).Scan(&exists)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if exists > 0 {
		return ErrUserExists
	}

	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}

	_, err = db.Exec("INSERT INTO users (name, email, password, date ,user_key ,rules, wallet_id) VALUES (?, ?, ?, ?, ?, ?, ?)",
		name, mail, hashedPassword, time.Now(), gen_key(), 3, genWallet())
	if err != nil {
		return err
	}

	token := genToken(32)
	expires := time.Now().Add(24 * time.Hour)

	_, err = db.Exec(
		"UPDATE users SET confirm_token=?, token_expires_at=? WHERE name=?",
		token, expires, name,
	)
	if err != nil {
		return fmt.Errorf("не смог сохранить токен подтверждения: %w", err)
	}
	sendConfirmMail(mail, token)

	return nil
}

func gen_key() string {
	prefix := "tkey-"
	characters := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	key := make([]byte, 50)
	for i := 0; i < 50; i++ {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(characters))))
		if err != nil {
			return ""
		}
		key[i] = characters[n.Int64()]
	}
	return prefix + string(key)
}

func genWallet() string {
	db := api.InitDB()
	defer db.Close()

	// Забираем MAX(id) и смотрим, есть ли вообще значение
	var maxID sql.NullInt64
	err := db.QueryRow("SELECT MAX(id) FROM users").Scan(&maxID)
	if err != nil {
		fmt.Errorf("ошибка при запросе MAX(id): %w", err)
		return ""
	}
	if !maxID.Valid {
		fmt.Errorf("в таблице users нет ни одной записи")
		return ""
	}

	wallet := fmt.Sprintf("T-WALLET-%d", maxID.Int64)
	return wallet
}

func genToken(length int) string {
	const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, length)
	for i := range b {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(letters))))
		b[i] = letters[n.Int64()]
	}
	return string(b)
}

func sendConfirmMail(to, token string) error {
	m := gomail.NewMessage()
	m.SetHeader("From", "no-reply@tytyber.ru")
	m.SetHeader("To", to)
	m.SetHeader("Subject", "Подтвердите email на Tytyber KRP")
	link := fmt.Sprintf("https://tytyber.ru/confirm?token=%s", token)
	m.SetBody("text/html", fmt.Sprintf(
		`<p>Привет, %s!</p>
     <p>Чтобы активировать аккаунт, нажми на ссылку:</p>
     <a href="%s">%s</a>
     <p>Ссылка действительна 24 часа.</p>`,
		to, link, link,
	))

	dialer := gomail.NewDialer("smtp.tytyber.ru", 587, "smtp-user", "smtp-pass")
	return dialer.DialAndSend(m)
}
