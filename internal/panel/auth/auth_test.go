package auth

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHashVerify(t *testing.T) {
	enc, err := HashPassword("senha-forte-123")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(enc, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("formato inesperado: %s", enc)
	}
	if !VerifyPassword(enc, "senha-forte-123") {
		t.Fatal("senha correta deveria verificar")
	}
	if VerifyPassword(enc, "outra-senha-456") {
		t.Fatal("senha errada não deveria verificar")
	}
	for _, g := range []string{"", "lixo", "$argon2id$v=19$m=1,t=1,p=1$a$b", "$argon2id$v=19$m=999999999,t=2,p=1$AAAA$AAAA", "$argon2id$v=18$m=19456,t=2,p=1$AAAA$AAAA", "$argon2id$v=19$m=19456,t=2,p=1$!!$!!"} {
		if VerifyPassword(g, "senha-forte-123") {
			t.Fatalf("encoded inválido aceito: %q", g)
		}
	}
	enc2, _ := HashPassword("senha-forte-123")
	if enc == enc2 {
		t.Fatal("salt deveria ser aleatório")
	}
}

func TestValidatePassword(t *testing.T) {
	if err := ValidatePassword("12345678901"); err == nil || err.Error() != "A senha precisa ter pelo menos 12 caracteres." {
		t.Fatalf("11 chars: %v", err)
	}
	if err := ValidatePassword("123456789012"); err != nil {
		t.Fatal(err)
	}
	if err := ValidatePassword(strings.Repeat("é", 12)); err != nil {
		t.Fatalf("runes: %v", err)
	}
	if err := ValidatePassword(strings.Repeat("a", 257)); err == nil {
		t.Fatal("257 deveria falhar")
	}
	if err := ValidatePassword(strings.Repeat("a", 256)); err != nil {
		t.Fatal(err)
	}
}

func TestToken(t *testing.T) {
	tok, h := NewToken()
	if len(tok) != 43 || h != HashToken(tok) || len(h) != 64 {
		t.Fatalf("token/hash inválidos: %q %q", tok, h)
	}
	tok2, _ := NewToken()
	if tok == tok2 {
		t.Fatal("tokens iguais")
	}
}

func TestLimiter(t *testing.T) {
	l := NewLimiter(5, 15*time.Minute)
	now := time.Now()
	for i := 0; i < 4; i++ {
		l.Fail("1.1.1.1", now)
	}
	if !l.Allowed("1.1.1.1", now) {
		t.Fatal("4 falhas ainda permitido")
	}
	l.Fail("1.1.1.1", now)
	if l.Allowed("1.1.1.1", now) {
		t.Fatal("5 falhas deveria bloquear")
	}
	if !l.Allowed("2.2.2.2", now) {
		t.Fatal("outro IP livre")
	}
	if !l.Allowed("1.1.1.1", now.Add(15*time.Minute+time.Second)) {
		t.Fatal("após janela deveria liberar")
	}
	l.Reset("1.1.1.1")
	if !l.Allowed("1.1.1.1", now) {
		t.Fatal("Reset deveria liberar")
	}
	// pruning: no growth
	l.Fail("3.3.3.3", now)
	l.Allowed("3.3.3.3", now.Add(time.Hour))
	l.mu.Lock()
	_, ok := l.fails["3.3.3.3"]
	l.mu.Unlock()
	if ok {
		t.Fatal("IP vazio deveria ser removido")
	}
}

func TestCheckOrigin(t *testing.T) {
	called := false
	h := CheckOrigin("https://x.duckdns.org", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
	do := func(method, origin string) *httptest.ResponseRecorder {
		called = false
		r := httptest.NewRequest(method, "/", nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := do("POST", "https://evil"); w.Code != 403 || called || !strings.Contains(w.Body.String(), "Origem não permitida.") {
		t.Fatalf("evil: %d %v", w.Code, called)
	}
	if w := do("POST", ""); w.Code != 403 || called {
		t.Fatalf("sem origin: %d", w.Code)
	}
	if w := do("POST", "https://x.duckdns.org"); w.Code != 200 || !called {
		t.Fatalf("ok: %d", w.Code)
	}
	if w := do("DELETE", "https://x.duckdns.org.evil.com"); w.Code != 403 {
		t.Fatalf("prefixo: %d", w.Code)
	}
	for _, m := range []string{"GET", "HEAD", "OPTIONS"} {
		if do(m, "https://evil"); !called {
			t.Fatalf("%s deveria passar", m)
		}
	}
}

type fakeChecker struct {
	valid map[string]bool
	err   error
}

func (f fakeChecker) SessionValid(h string, now time.Time) (bool, error) { return f.valid[h], f.err }

func TestRequireSession(t *testing.T) {
	tok, hash := NewToken()
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true })
	run := func(c fakeChecker, cookie string) *httptest.ResponseRecorder {
		called = false
		r := httptest.NewRequest("GET", "/", nil)
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: SessionCookie, Value: cookie})
		}
		w := httptest.NewRecorder()
		RequireSession(c, SessionCookie, next).ServeHTTP(w, r)
		return w
	}
	ok := fakeChecker{valid: map[string]bool{hash: true}}
	w := run(ok, "")
	if w.Code != 401 || called || strings.TrimSpace(w.Body.String()) != `{"error":"Não autenticado."}` || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("sem cookie: %d %q %s", w.Code, w.Body.String(), w.Header().Get("Content-Type"))
	}
	if w := run(ok, "invalido"); w.Code != 401 || called {
		t.Fatalf("inválido: %d", w.Code)
	}
	if w := run(ok, tok); w.Code != 200 || !called {
		t.Fatalf("válido: %d", w.Code)
	}
	// Only the configured name counts: a cookie under the other name is no session.
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(&http.Cookie{Name: DevSessionCookie, Value: tok})
	called = false
	w = httptest.NewRecorder()
	RequireSession(ok, SessionCookie, next).ServeHTTP(w, r)
	if w.Code != 401 || called {
		t.Fatalf("other name: %d", w.Code)
	}
	w = run(fakeChecker{err: http.ErrAbortHandler}, tok)
	if w.Code != 500 || called || strings.TrimSpace(w.Body.String()) != `{"error":"Erro interno."}` {
		t.Fatalf("erro: %d %q", w.Code, w.Body.String())
	}
}

func TestCookieName(t *testing.T) {
	if CookieName(false) != "__Host-lh_session" || SessionCookie != "__Host-lh_session" {
		t.Fatalf("prod name %q", CookieName(false))
	}
	if CookieName(true) != "lh_session" || DevSessionCookie != "lh_session" {
		t.Fatalf("dev name %q", CookieName(true))
	}
}

func TestClientIP(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "9.9.9.9:1234"
	r.Header.Set("X-Forwarded-For", "1.2.3.4")
	if ClientIP(r) != "9.9.9.9" {
		t.Fatal(ClientIP(r))
	}
	r.RemoteAddr = "semporta"
	if ClientIP(r) != "semporta" {
		t.Fatal("fallback")
	}
}

func TestLimiterTakeConcurrent(t *testing.T) {
	l := NewLimiter(5, 15*time.Minute)
	now := time.Now()
	var wg sync.WaitGroup
	var mu sync.Mutex
	n := 0
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if l.Take("1.1.1.1", now) {
				mu.Lock()
				n++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if n != 5 {
		t.Fatalf("Take true %d vezes, esperado 5", n)
	}
	l.Reset("1.1.1.1")
	if !l.Take("1.1.1.1", now) {
		t.Fatal("Reset deveria liberar")
	}
}

func TestLimiterSweepAndIPv6(t *testing.T) {
	l := NewLimiter(5, 15*time.Minute)
	now := time.Now()
	l.Fail("9.9.9.9", now)
	for i := 0; i < sweepThreshold+1; i++ {
		l.Fail(fmt.Sprintf("10.%d.%d.1", i/256, i%256), now.Add(time.Hour))
	}
	l.Fail("8.8.8.8", now.Add(time.Hour))
	l.mu.Lock()
	_, ok := l.fails["9.9.9.9"]
	l.mu.Unlock()
	if ok {
		t.Fatal("IP antigo deveria ter sido varrido")
	}
	l2 := NewLimiter(2, time.Minute)
	l2.Fail("2001:db8:1:2::1", now)
	l2.Fail("2001:db8:1:2:ffff::9", now)
	if l2.Allowed("2001:db8:1:2::77", now) {
		t.Fatal("mesmo /64 deveria compartilhar orçamento")
	}
	if !l2.Allowed("2001:db8:1:3::1", now) {
		t.Fatal("outro /64 deveria estar livre")
	}
}

func TestLimiterRecent(t *testing.T) {
	l := NewLimiter(5, 15*time.Minute)
	now := time.Now()
	if n := l.Recent("1.2.3.4", now); n != 0 {
		t.Fatalf("got %d", n)
	}
	l.Take("1.2.3.4", now)
	l.Take("1.2.3.4", now)
	if n := l.Recent("1.2.3.4", now); n != 2 {
		t.Fatalf("got %d", n)
	}
	if n := l.Recent("1.2.3.4", now.Add(16*time.Minute)); n != 0 {
		t.Fatalf("outside the window: %d", n)
	}
}
