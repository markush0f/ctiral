package main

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
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	sessionCookieName = "ctiral_session"
	sessionTTL        = 7 * 24 * time.Hour
	pbkdf2Iterations  = 600000
	loginMaxAttempts  = 5
	loginWindow       = 15 * time.Minute
)

var usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9._-]{2,64}$`)

func hashPassword(password string) (string, error) {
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

func verifyPassword(encoded, password string) bool {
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

func setAdminCredentials(username, password string) error {
	user := strings.TrimSpace(username)
	if !usernamePattern.MatchString(user) {
		return errors.New("usuario inválido (2-64 caracteres alfanuméricos, ., _ o -)")
	}
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	st, err := loadState(stateFile)
	if err != nil {
		return err
	}
	st.AdminUser = user
	st.AdminPassHash = hash
	return saveState(stateFile, st)
}

func runSetPassword(w io.Writer, r io.Reader, args []string) error {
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
	if err := setAdminCredentials(user, password); err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "Usuario admin %q guardado en %s\n", user, stateFile)
	return err
}

func signSessionToken(secret []byte, username string, exp time.Time) (string, error) {
	nonce, err := randomHex(8)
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

func verifySessionToken(secret []byte, token string, now time.Time) (string, time.Time, bool) {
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

func isHTTPSRequest(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// loginLimiter tracks recent failed login attempts per client IP to throttle brute force.
type loginLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{attempts: make(map[string][]time.Time)}
}

func (l *loginLimiter) allow(ip string, now time.Time) bool {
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
	return len(recent) < loginMaxAttempts
}

func (l *loginLimiter) recordFailure(ip string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.attempts[ip] = append(l.attempts[ip], now)
}

func (l *loginLimiter) reset(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, ip)
}
