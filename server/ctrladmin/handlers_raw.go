package ctrladmin

import (
	"crypto/subtle"
	"fmt"
	"net/http"

	"github.com/gorilla/sessions"
)

func (c *Controller) ServeLoginDo(w http.ResponseWriter, r *http.Request) {
	session := r.Context().Value(CtxSession).(*sessions.Session)
	username := r.FormValue("username")
	password := r.FormValue("password")
	if username == "" || password == "" {
		sessAddFlashW(session, []string{"please provide username and password"})
		sessLogSave(session, w, r)
		http.Redirect(w, r, c.resolveProxyPath("/admin/login"), http.StatusSeeOther)
		return
	}
	user, err := c.dbc.GetUserByName(username)
	if err != nil {
		sessAddFlashW(session, []string{fmt.Sprintf("error finding user: %v", err)})
		sessLogSave(session, w, r)
		http.Redirect(w, r, c.resolveProxyPath("/admin/login"), http.StatusSeeOther)
		return
	}
	if user == nil || subtle.ConstantTimeCompare([]byte(password), []byte(user.Password)) != 1 {
		sessAddFlashW(session, []string{"invalid username / password"})
		sessLogSave(session, w, r)
		http.Redirect(w, r, c.resolveProxyPath("/admin/login"), http.StatusSeeOther)
		return
	}
	// put the user name into the session. future endpoints after this one
	// are wrapped with WithUserSession() which will get the name from the
	// session and put the row into the request context
	session.Values["user"] = user.ID
	sessLogSave(session, w, r)
	http.Redirect(w, r, c.resolveProxyPath("/admin/home"), http.StatusSeeOther)
}

func (c *Controller) ServeLogout(w http.ResponseWriter, r *http.Request) {
	session := r.Context().Value(CtxSession).(*sessions.Session)
	session.Options.MaxAge = -1
	sessLogSave(session, w, r)
	http.Redirect(w, r, c.resolveProxyPath("/admin/login"), http.StatusSeeOther)
}
