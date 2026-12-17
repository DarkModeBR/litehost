package api

import (
	"errors"
	"net/http"
	"time"

	"litehost/internal/panel/auth"
	"litehost/internal/panel/store"
)

const (
	settingAdminHash = "admin_hash"
	maxPasswordBytes = 1024
	verifyWait       = 2 * time.Second
	maxFailDelay     = 5 * time.Second
)

// failDelay holds a wrong-password answer for min(unit × recent attempts from ip, 5 s): the
// "atraso progressivo" of spec §7.10 (M10). It runs after the argon2 slot is released, so a
// waiting attacker holds no verification slot, and it ends early if the client goes away.
func (s *server) failDelay(r *http.Request, ip string) {
	unit := s.cfg.LoginDelayUnit
	if unit <= 0 {
		unit = time.Second
	}
	d := min(time.Duration(s.lim.Recent(ip, time.Now()))*unit, maxFailDelay)
	if d <= 0 {
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-r.Context().Done():
	}
}

// verify checks pw against the admin hash, holding one of the two verification slots (R14).
// busy is true when no slot freed up within 2 s.
func (s *server) verify(r *http.Request, pw string) (ok, busy bool, err error) {
	select {
	case s.verifySem <- struct{}{}:
	default:
		t := time.NewTimer(verifyWait)
		defer t.Stop()
		select {
		case s.verifySem <- struct{}{}:
		case <-t.C:
			return false, true, nil
		case <-r.Context().Done():
			return false, true, nil
		}
	}
	defer func() { <-s.verifySem }()
	hash, err := s.st.GetSetting(settingAdminHash)
	if errors.Is(err, store.ErrNotFound) {
		return false, false, errors.New("senha do administrador não configurada")
	}
	if err != nil {
		return false, false, err
	}
	if len(pw) == 0 || len(pw) > maxPasswordBytes {
		return false, false, nil
	}
	return auth.VerifyPassword(hash, pw), false, nil
}

// newSession creates a session and sets its cookie.
func (s *server) newSession(w http.ResponseWriter) error {
	tok, hash := auth.NewToken()
	if err := s.st.CreateSession(hash, time.Now().Add(auth.SessionTTL)); err != nil {
		return err
	}
	// Over HTTPS: __Host-lh_session, Secure, Path=/, no Domain (what the __Host- prefix requires).
	http.SetCookie(w, &http.Cookie{
		Name: auth.CookieName(s.cfg.Dev), Value: tok, Path: "/", MaxAge: int(auth.SessionTTL / time.Second),
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: !s.cfg.Dev,
	})
	s.dropLegacyCookie(w)
	return nil
}

func (s *server) clearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: auth.CookieName(s.cfg.Dev), Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: !s.cfg.Dev,
	})
	s.dropLegacyCookie(w)
}

// dropLegacyCookie expires, over HTTPS, the cookie the panel used before the __Host- name.
func (s *server) dropLegacyCookie(w http.ResponseWriter) {
	if s.cfg.Dev {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: auth.DevSessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: true,
	})
}

func (s *server) login(w http.ResponseWriter, r *http.Request) {
	ip := auth.ClientIP(r)
	if !s.lim.Take(ip, time.Now()) {
		writeError(w, http.StatusTooManyRequests, "Muitas tentativas; tente novamente mais tarde.")
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	ok, busy, err := s.verify(r, body.Password)
	switch {
	case busy:
		writeError(w, http.StatusTooManyRequests, "Muitas tentativas; tente novamente em instantes.")
		return
	case err != nil:
		internalError(w, r, err)
		return
	case !ok:
		s.failDelay(r, ip)
		writeError(w, http.StatusUnauthorized, "Senha incorreta.")
		return
	}
	s.lim.Reset(ip)
	if err := s.newSession(w); err != nil {
		internalError(w, r, err)
		return
	}
	writeOK(w)
}

func (s *server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(auth.CookieName(s.cfg.Dev)); err == nil && c.Value != "" {
		if err := s.st.DeleteSession(auth.HashToken(c.Value)); err != nil {
			internalError(w, r, err)
			return
		}
	}
	s.clearCookie(w)
	writeOK(w)
}

func (s *server) me(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": true, "version": s.cfg.Version})
}

func (s *server) changePassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if err := auth.ValidatePassword(body.New); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// A stolen session must not be a way to brute-force the current password.
	ip := auth.ClientIP(r)
	if !s.lim.Take(ip, time.Now()) {
		writeError(w, http.StatusTooManyRequests, "Muitas tentativas; tente novamente mais tarde.")
		return
	}
	ok, busy, err := s.verify(r, body.Current)
	switch {
	case busy:
		writeError(w, http.StatusTooManyRequests, "Muitas tentativas; tente novamente em instantes.")
		return
	case err != nil:
		internalError(w, r, err)
		return
	case !ok:
		s.failDelay(r, ip)
		writeError(w, http.StatusForbidden, "A senha atual está incorreta.")
		return
	}
	s.lim.Reset(ip)
	hash, err := auth.HashPassword(body.New)
	if err != nil {
		internalError(w, r, err)
		return
	}
	if err := s.st.SetSetting(settingAdminHash, hash); err != nil {
		internalError(w, r, err)
		return
	}
	if err := s.st.DeleteAllSessions(); err != nil {
		internalError(w, r, err)
		return
	}
	if err := s.newSession(w); err != nil {
		internalError(w, r, err)
		return
	}
	writeOK(w)
}
