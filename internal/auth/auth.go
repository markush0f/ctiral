package auth

import (
	"bufio"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"ctiral/internal/config"
)

const (
	SessionCookieName = "ctiral_session"
	SessionTTL        = 7 * 24 * time.Hour
	pbkdf2Iterations  = 600000
	LoginMaxAttempts  = 5
	loginWindow       = 15 * time.Minute
)

func HashPassword(password string) (string, error) {
	if len(password) < 8 {
		return "", errors.New("la contraseña debe tener al menos 8 caracteres")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	dk, err := pbkdf2.Key(sha256.New, password, salt, pbkdf2Iterations, 32)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", pbkdf2Iterations, hex.EncodeToString(salt), hex.EncodeToString(dk)), nil
}

func VerifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	iters, err := strconv.Atoi(parts[1])
	if err != nil || iters < 100000 {
		return false
	}
	salt, err := hex.DecodeString(parts[2])
	if err != nil || len(salt) == 0 {
		return false
	}
	want, err := hex.DecodeString(parts[3])
	if err != nil || len(want) == 0 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iters, len(want))
	if err != nil {
		return false
	}
	return hmac.Equal(got, want)
}

func SetAdminCredentials(username, password string) error {
	user := strings.TrimSpace(username)
	if !config.UsernamePattern.MatchString(user) {
		return errors.New("usuario inválido (2-64 caracteres alfanuméricos, ., _ o -)")
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	config.StateMu.Lock()
	defer config.StateMu.Unlock()
	st, err := config.LoadState(config.StateFile)
	if err != nil {
		return err
	}
	st.AdminUser = user
	st.AdminPassHash = hash
	return config.SaveState(config.StateFile, st)
}

func RunSetPassword(w io.Writer, r io.Reader, args []string) error {
	if len(args) > 1 {
		return errors.New("uso: ctiral set-password [USUARIO]")
	}
	reader := bufio.NewReader(r)
	user := ""
	if len(args) == 1 {
		user = strings.TrimSpace(args[0])
	} else {
		fmt.Fprint(w, "Usuario admin [admin]: ")
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		user = strings.TrimSpace(line)
		if user == "" {
			user = "admin"
		}
	}
	fmt.Fprint(w, "Contraseña (mín. 8 caracteres): ")
	passLine, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	password := strings.TrimRight(passLine, "\r\n")
	if err := SetAdminCredentials(user, password); err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "Usuario admin %q guardado en %s\n", user, config.StateFile)
	return err
}

func SignSessionToken(secret []byte, username string, exp time.Time) (string, error) {
	nonce, err := config.RandomHex(8)
	if err != nil {
		return "", err
	}
	payload := fmt.Sprintf("%s|%d|%s", username, exp.Unix(), nonce)
	encoded := base64.RawURLEncoding.EncodeToString([]byte(payload))
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(encoded))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encoded + "." + sig, nil
}

func VerifySessionToken(secret []byte, token string, now time.Time) (string, time.Time, bool) {
	encoded, sigText, ok := strings.Cut(token, ".")
	if !ok || encoded == "" || sigText == "" || len(secret) == 0 {
		return "", time.Time{}, false
	}
	gotSig, err := base64.RawURLEncoding.DecodeString(sigText)
	if err != nil {
		return "", time.Time{}, false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(encoded))
	if !hmac.Equal(gotSig, mac.Sum(nil)) {
		return "", time.Time{}, false
	}
	rawPayload, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", time.Time{}, false
	}
	parts := strings.Split(string(rawPayload), "|")
	if len(parts) != 3 || parts[0] == "" {
		return "", time.Time{}, false
	}
	expUnix, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return "", time.Time{}, false
	}
	exp := time.Unix(expUnix, 0)
	if now.After(exp) {
		return "", time.Time{}, false
	}
	return parts[0], exp, true
}

func IsHTTPSRequest(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// LoginLimiter tracks recent failed login attempts per client IP to throttle brute force.
type LoginLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
}

func NewLoginLimiter() *LoginLimiter {
	return &LoginLimiter{attempts: make(map[string][]time.Time)}
}

func (l *LoginLimiter) Allow(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-loginWindow)
	var recent []time.Time
	for _, ts := range l.attempts[ip] {
		if ts.After(cutoff) {
			recent = append(recent, ts)
		}
	}
	if len(recent) == 0 {
		delete(l.attempts, ip)
		return true
	}
	l.attempts[ip] = recent
	return len(recent) < LoginMaxAttempts
}

func (l *LoginLimiter) RecordFailure(ip string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.attempts[ip] = append(l.attempts[ip], now)
}

func (l *LoginLimiter) Reset(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, ip)
}
