package utils

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"math/big"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/alexedwards/argon2id"
	"golang.org/x/crypto/bcrypt"
)

var ErrInstancePasswordPolicy = errors.New("SSH 密码须为 8–64 位可打印非空白字符，并同时包含字母与数字或符号")

func instancePasswordBytes(password string) ([]byte, error) {
	length := utf8.RuneCountInString(password)
	if length < 8 || length > 64 || !utf8.ValidString(password) {
		return nil, ErrInstancePasswordPolicy
	}
	var letter, digitOrSymbol bool
	for _, char := range password {
		if !unicode.IsPrint(char) || unicode.IsSpace(char) {
			return nil, ErrInstancePasswordPolicy
		}
		letter = letter || unicode.IsLetter(char)
		digitOrSymbol = digitOrSymbol || unicode.IsDigit(char) || unicode.IsPunct(char) || unicode.IsSymbol(char)
	}
	if !letter || !digitOrSymbol {
		return nil, ErrInstancePasswordPolicy
	}
	return []byte(password), nil
}

func GenerateInstanceSSHPassword() (string, error) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	limit := big.NewInt(int64(len(alphabet)))
	var password [16]byte
	for {
		for i := range password {
			index, err := rand.Int(rand.Reader, limit)
			if err != nil {
				return "", err
			}
			password[i] = alphabet[index.Int64()]
		}
		if _, err := instancePasswordBytes(string(password[:])); err == nil {
			return string(password[:]), nil
		}
	}
}

func HashInstanceSSHPassword(password string) (string, error) {
	input, err := instancePasswordBytes(password)
	if err != nil {
		return "", err
	}
	if len(input) > 72 {
		// bcrypt only accepts 72 bytes, which can be fewer than 64 Unicode characters.
		return argon2id.CreateHash(password, argon2id.DefaultParams)
	}
	hash, err := bcrypt.GenerateFromPassword(input, bcrypt.DefaultCost)
	return string(hash), err
}

func CheckInstanceSSHPassword(hash string, password []byte) bool {
	input, err := instancePasswordBytes(string(password))
	if err != nil {
		return false
	}
	if strings.HasPrefix(hash, "$argon2id$") {
		ok, err := argon2id.ComparePasswordAndHash(string(input), hash)
		return err == nil && ok
	}
	if len(input) > 72 {
		// Read-only compatibility with existing bcrypt records for long UTF-8 passwords.
		legacy := sha256.New()
		legacy.Write(input)
		input = legacy.Sum([]byte{0})
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), input) == nil
}
