// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package handler

import (
	"errors"
	"html"
	"net/http"
	"net/url"
	"strings"

	"github.com/mikuta0407/buropher/internal/db"
	"github.com/mikuta0407/buropher/internal/domain"
	"github.com/mikuta0407/buropher/internal/repository"
)

// このファイルは AccountController のうちパスワード再発行（lost_password）と
// 自己登録（register / activate / activation_email）の移植。

// routesAccountRecovery は lost_password / register / activate / activation_email のルート（routesAccount から呼ぶ）。
func (a *App) routesAccountRecovery(r Router) {
	skip := Skip(FilterLoginRequired, FilterPasswordChange)
	for _, m := range []string{http.MethodGet, http.MethodPost} {
		// match 'account/register', :to => 'account#register', :via => [:get, :post], :as => 'register'
		a.Handle(r, m, "/account/register", AccountController, "register", a.AccountRegister, skip)
		// match 'account/lost_password', :to => 'account#lost_password', :via => [:get, :post], :as => 'lost_password'
		// lost_password は 2 要素認証の有効化を求められている間も使える（#44360）
		a.Handle(r, m, "/account/lost_password", AccountController, "lost_password", a.AccountLostPassword,
			Skip(FilterLoginRequired, FilterPasswordChange, FilterTwofaActivation))
	}
	// match 'account/activate', :to => 'account#activate', :via => :get
	a.Handle(r, http.MethodGet, "/account/activate", AccountController, "activate", a.AccountActivate, skip)
	// get 'account/activation_email', :to => 'account#activation_email', :as => 'activation_email'
	a.Handle(r, http.MethodGet, "/account/activation_email", AccountController, "activation_email", a.AccountActivationEmail, skip)
}

// settingURL は Mailer の url_for（Setting.protocol と Setting.host_name を使った絶対 URL）。
func (a *App) settingURL(path string) string {
	proto := a.Settings.String("protocol")
	if proto == "" {
		proto = "http"
	}
	return proto + "://" + strings.TrimRight(a.Settings.String("host_name"), "/") + path
}

// recoveryTokenExpired は Token#expired?（recovery / register は作成から 1 日）。
func (a *App) tokenExpired(t *domain.Token) bool {
	v := repository.TokenValidity(t.Action, a.Settings.Int("autologin"))
	if v == 0 {
		return false
	}
	return !t.CreatedAt.After(a.now().Add(-v))
}

// passwordPolicyData はパスワード欄の注記（text_caracters_minimum / text_characters_must_contain）のデータ。
func (a *App) passwordPolicyData(c *Req, data map[string]any) {
	data["PasswordMinLength"] = a.Settings.String("password_min_length")
	var classes []string
	for _, k := range a.Settings.Strings("password_required_char_classes") {
		classes = append(classes, c.L("label_password_char_class_"+k))
	}
	data["PasswordCharClasses"] = strings.Join(classes, ", ")
}

// ---------------------------------------------------------------- lost_password

// AccountLostPassword は account#lost_password（GET / POST /account/lost_password）。
func (a *App) AccountLostPassword(c *Req) {
	if !a.Settings.Bool("lost_password") {
		c.Redirect("/")
		return
	}
	p := c.Params()
	s := c.Session()
	prt := p.String("token")
	if prt == "" && s != nil {
		prt = s.GetString("password_recovery_token")
	}
	if prt != "" {
		a.passwordRecovery(c, prt)
		return
	}
	if c.R.Method == http.MethodPost {
		email := strings.TrimSpace(p.String("mail"))
		user, err := repository.FindUserByMail(c.Ctx(), a.DB, email)
		if err != nil && !errors.Is(err, repository.ErrNotFound) {
			a.serverError(c, err)
			return
		}
		// アカウントの有無・状態（未有効化・ロック中・パスワード変更不可）が応答から分からないよう、
		// どの場合も同じメッセージでログイン画面へリダイレクトする（#44245 / 7.0.4 #44817）
		switch {
		case user == nil:
		case user.Active() && a.changePasswordAllowed(c, user):
			if err := a.sendLostPassword(c, user, email); err != nil {
				a.serverError(c, err)
				return
			}
		case user.Registered() && a.Settings.String("self_registration") == "1":
			// メールでの有効化を待っているアカウントには有効化のメールを送り直す
			if err := a.sendActivationMail(c, user); err != nil {
				a.serverError(c, err)
				return
			}
		}
		c.Flash().SetNotice(c.L("notice_account_lost_email_sent"))
		c.Redirect("/login")
		return
	}
	c.Render("account/lost_password", nil)
}

// sendLostPassword は recovery トークンを作り、パスワード再設定のメールを送る。
func (a *App) sendLostPassword(c *Req, user *domain.User, email string) error {
	token, err := repository.CreateToken(c.Ctx(), a.DB, user.ID, repository.TokenRecovery)
	if err != nil {
		return err
	}
	// 送信先は入力されたアドレスと一致するユーザーのアドレス（パラメータそのものは使わない）
	recipient := user.Mail
	if addrs, err := repository.UserEmailAddresses(c.Ctx(), a.DB, user.ID, false); err == nil {
		for _, ad := range addrs {
			if strings.EqualFold(ad.Address, email) {
				recipient = ad.Address
				break
			}
		}
	}
	a.deliver("lost_password", a.accountMailer().LostPassword(c.Ctx(), user, recipient,
		a.settingURL("/account/lost_password?token="+url.QueryEscape(token.Value))))
	return nil
}

// passwordRecovery は lost_password のトークンがある場合（パスワード再設定フォーム）。
func (a *App) passwordRecovery(c *Req, prt string) {
	s := c.Session()
	token, err := repository.FindToken(c.Ctx(), a.DB, repository.TokenRecovery, prt, 0, a.now())
	if err != nil {
		if !errors.Is(err, repository.ErrNotFound) {
			a.serverError(c, err)
			return
		}
		c.Redirect("/")
		return
	}
	if a.tokenExpired(token) {
		// 期限切れのトークンをセッションから消してやり直させる
		if s != nil {
			s.Delete("password_recovery_token")
		}
		c.Flash().SetError(c.L("error_token_expired"))
		c.Redirect("/account/lost_password")
		return
	}
	// トークンを URL から取り除くため、セッションに移してリダイレクトする
	if c.R.URL.Query().Get("token") != "" {
		if s != nil {
			s.Set("password_recovery_token", token.Value)
		}
		c.Redirect("/account/lost_password")
		return
	}
	user, err := repository.GetUser(c.Ctx(), a.DB, token.UserID)
	if err != nil || !user.Active() {
		c.Redirect("/")
		return
	}
	m, err := a.loadUserModel(c, user)
	if err != nil {
		a.serverError(c, err)
		return
	}
	if c.R.Method == http.MethodPost {
		p := c.Params()
		newPw := p.String("new_password")
		ok := false
		// 有効期限切れによる変更要求も含む（7.0.3 #44673）
		if a.mustChangePassword(user) {
			ok, _ = a.checkPassword(c, user, newPw)
		}
		if ok {
			c.Flash().Now("error", c.L("notice_new_password_must_be_different"))
		} else {
			conf := p.String("new_password_confirmation")
			m.password, m.passwordConfirmation = &newPw, &conf
			m.MustChangePassword = false
			saved, err := a.saveUser(c, m)
			if err != nil {
				a.serverError(c, err)
				return
			}
			if saved {
				if err := repository.DeleteToken(c.Ctx(), a.DB, user.ID, repository.TokenRecovery, token.Value); err != nil {
					a.logger().Error("delete recovery token", "err", err)
				}
				// 送信者は再設定したユーザー本人（X-Redmine-Sender。IP アドレスも記載される。#44173）
				a.deliver("password_updated", a.accountMailer().PasswordUpdated(c.Ctx(), user, user))
				c.Flash().SetNotice(c.L("notice_account_password_updated"))
				c.Redirect("/login")
				return
			}
		}
	}
	c.NoStore()
	data := map[string]any{"User": m, "Token": token.Value}
	a.passwordPolicyData(c, data)
	c.Render("account/password_recovery", data)
}

// ---------------------------------------------------------------- register

// selfRegistration は Setting.self_registration?（"0" 以外）。
func (a *App) selfRegistration() bool {
	v := a.Settings.String("self_registration")
	return v != "" && v != "0"
}

// authSourceRegistration は session[:auth_source_registration]（オンザフライ作成に失敗したときの login と auth_source_id）。
func authSourceRegistration(c *Req) (login string, sourceID int64, ok bool) {
	s := c.Session()
	if s == nil {
		return "", 0, false
	}
	v, _ := s.Get("auth_source_registration").(map[string]any)
	if v == nil {
		return "", 0, false
	}
	login, _ = v["login"].(string)
	switch n := v["auth_source_id"].(type) {
	case float64:
		sourceID = int64(n)
	case int64:
		sourceID = n
	case int:
		sourceID = int64(n)
	}
	return login, sourceID, true
}

// AccountRegister は account#register（GET / POST /account/register）。
func (a *App) AccountRegister(c *Req) {
	login, sourceID, fromAuthSource := authSourceRegistration(c)
	if fromAuthSource && a.ssoRequired(c) {
		// buropher 拡張: SSO 必須モードでは認証方式からの登録（パスワードでのログインを伴う）を受け付けない
		c.Session().Delete("auth_source_registration")
		c.Flash().SetError(c.L("buropher.sso.notice_password_login_disabled"))
		c.Redirect("/login")
		return
	}
	if !a.selfRegistration() && !fromAuthSource {
		c.Redirect("/")
		return
	}
	var m *userModel
	if c.R.Method != http.MethodPost {
		if s := c.Session(); s != nil {
			s.Delete("auth_source_registration")
		}
		m = a.newUserModel(c)
		m.Language = c.Loc.Lang
	} else {
		p := c.Params()
		m = a.newUserModel(c)
		// User.new（language は Setting.default_language ではなく params から）
		m.Language = ""
		userParams := p.Map("user")
		m.assignSafeAttributes(userParams, c.User)
		m.assignPref(p.Map("pref"))
		m.AdminFlag = false
		m.Status = domain.StatusRegistered
		if fromAuthSource {
			m.Status = domain.StatusActive
			m.Login = login
			id := sourceID
			m.AuthSourceID = &id
			ok, err := a.saveUser(c, m)
			if err != nil {
				a.serverError(c, err)
				return
			}
			if ok {
				c.Session().Delete("auth_source_registration")
				u, err := repository.GetUser(c.Ctx(), a.DB, m.ID)
				if err != nil {
					a.serverError(c, err)
					return
				}
				if a.loginAfterRegistration(c, u) {
					return
				}
				a.setLoggedUser(c, u)
				c.Flash().SetNotice(c.L("notice_account_activated"))
				c.Redirect("/my/account")
				return
			}
		} else {
			var pw, conf string
			if userParams != nil {
				pw, conf = userParams.String("password"), userParams.String("password_confirmation")
			}
			if strings.TrimSpace(pw) != "" || strings.TrimSpace(conf) != "" {
				m.password, m.passwordConfirmation = &pw, &conf
			}
			var done bool
			switch a.Settings.String("self_registration") {
			case "1":
				done = a.registerByEmailActivation(c, m)
			case "3":
				done = a.registerAutomatically(c, m)
			default:
				done = a.registerManuallyByAdministrator(c, m)
			}
			if done || c.Halted() {
				return
			}
		}
	}
	c.NoStore()
	a.renderRegister(c, m)
}

// renderRegister は account/register を描画する。
func (a *App) renderRegister(c *Req, m *userModel) {
	showAll := a.Settings.Bool("show_custom_fields_on_registration")
	var tags []any
	for _, cv := range m.customValues {
		if (showAll && cv.Field.Editable) || cv.Field.IsRequired {
			tags = append(tags, customFieldTagWithLabel("user", cv, m.errors.Include(cv.Field.Name)))
		}
	}
	data := map[string]any{
		"User":                 m,
		"CustomFieldTags":      tags,
		"ForceDefaultLanguage": a.Settings.Bool("force_default_language_for_loggedin"),
	}
	a.passwordPolicyData(c, data)
	data["LastnameBeforeFirstname"] = domain.LastnameBeforeFirstname(a.Settings.String("user_format"))
	c.Render("account/register", data)
}

// registerByEmailActivation は AccountController#register_by_email_activation。保存できれば true（リダイレクト済み）。
func (a *App) registerByEmailActivation(c *Req, m *userModel) bool {
	ok, err := a.saveUser(c, m)
	if err != nil {
		a.serverError(c, err)
		return true
	}
	if !ok {
		return false
	}
	a.sendActivationEmail(c, m.User, m.mail)
	return true
}

// sendActivationMail は register トークンを作り Mailer.deliver_register を呼ぶ。
func (a *App) sendActivationMail(c *Req, u *domain.User) error {
	token, err := repository.CreateToken(c.Ctx(), a.DB, u.ID, repository.TokenRegister)
	if err != nil {
		return err
	}
	a.deliver("register", a.accountMailer().Register(c.Ctx(), u, a.settingURL("/account/activate?token="+url.QueryEscape(token.Value))))
	return nil
}

// sendActivationEmail は register トークンを作り Mailer.deliver_register を呼んで、ログイン画面へリダイレクトする。
func (a *App) sendActivationEmail(c *Req, u *domain.User, mail string) {
	u.Mail = mail
	if err := a.sendActivationMail(c, u); err != nil {
		a.serverError(c, err)
		return
	}
	c.Flash().SetNotice(c.L("notice_account_register_done", map[string]any{"email": html.EscapeString(mail)}))
	c.Redirect("/login")
}

// registerAutomatically は AccountController#register_automatically。
func (a *App) registerAutomatically(c *Req, m *userModel) bool {
	m.Status = domain.StatusActive
	ok, err := a.saveUser(c, m)
	if err != nil {
		a.serverError(c, err)
		return true
	}
	if !ok {
		return false
	}
	if a.ssoRequired(c) {
		// buropher 拡張: SSO 必須モードではパスワードで作ったアカウントでログインさせない
		// （管理者以外のパスワードログインは拒否しているため、登録直後のセッションだけが抜け道になる）
		c.Flash().SetNotice(c.L("notice_account_activated"))
		c.Redirect("/login")
		return true
	}
	if err := repository.UpdateLastLogin(c.Ctx(), a.DB, m.ID, a.now()); err != nil {
		a.logger().Error("update last login", "err", err)
	}
	u, err := repository.GetUser(c.Ctx(), a.DB, m.ID)
	if err != nil {
		a.serverError(c, err)
		return true
	}
	if a.loginAfterRegistration(c, u) {
		return true
	}
	a.setLoggedUser(c, u)
	c.Flash().SetNotice(c.L("notice_account_activated"))
	c.Redirect("/my/account")
	return true
}

// loginAfterRegistration は登録で有効になったユーザーをログインさせずに終える場合に true を返す
// （ログイン画面へリダイレクト済み）。buropher 拡張: SSO 必須モードでは管理者以外のパスワード（ローカル・LDAP）
// によるログインを認めないため、自動有効化・LDAP ユーザーの登録の直後にもセッションを開始しない。
// 開始すると、SSO を経ずにパスワードで作ったアカウントでログインしたままにできた。
func (a *App) loginAfterRegistration(c *Req, u *domain.User) bool {
	if a.localLoginAllowed(c, u) {
		return false
	}
	c.Flash().SetNotice(c.L("notice_account_activated"))
	c.Flash().SetError(c.L("buropher.sso.notice_password_login_disabled"))
	c.Redirect("/login")
	return true
}

// registerManuallyByAdministrator は AccountController#register_manually_by_administrator。
func (a *App) registerManuallyByAdministrator(c *Req, m *userModel) bool {
	ok, err := a.saveUser(c, m)
	if err != nil {
		a.serverError(c, err)
		return true
	}
	if !ok {
		return false
	}
	// 管理者へ有効化依頼のメール
	a.deliver("account_activation_request", a.accountMailer().AccountActivationRequest(c.Ctx(), m.User,
		a.settingURL("/users?sort_key=created_on&sort_order=desc&status=2")))
	a.accountPending(c, m.User, "/login")
	return true
}

// errActivationRollback は有効化のトランザクションを取り消す（ユーザーが登録済みでなくなっていた）。
var errActivationRollback = errors.New("activation: user is no longer registered")

// AccountActivate は account#activate（GET /account/activate?token=）。
func (a *App) AccountActivate(c *Req) {
	tok := c.Params().String("token")
	if !a.selfRegistration() || strings.TrimSpace(tok) == "" {
		c.Redirect("/")
		return
	}
	token, err := repository.FindToken(c.Ctx(), a.DB, repository.TokenRegister, tok, 0, a.now())
	if err != nil || a.tokenExpired(token) {
		c.Redirect("/")
		return
	}
	user, err := repository.GetUser(c.Ctx(), a.DB, token.UserID)
	if err != nil || !user.Registered() {
		c.Redirect("/")
		return
	}
	// トークンの消費と「登録済み → 有効」の変更を 1 トランザクションで条件付きに行う。読み込んだ後に
	// 管理者がロックした（status が変わった）場合や、同じトークンが並行して使われた場合は有効にしない
	activated := false
	err = a.DB.WithTx(c.Ctx(), func(tx *db.Tx) error {
		ok, err := repository.ConsumeToken(c.Ctx(), tx, repository.TokenRegister, token.Value)
		if err != nil || !ok {
			return err
		}
		ok, err = repository.UpdateUserStatusFrom(c.Ctx(), tx, user.ID, domain.StatusRegistered, domain.StatusActive, a.now())
		if err != nil {
			return err
		}
		if !ok {
			return errActivationRollback
		}
		activated = true
		return nil
	})
	if err != nil && !errors.Is(err, errActivationRollback) {
		a.serverError(c, err)
		return
	}
	if !activated {
		c.Redirect("/")
		return
	}
	c.Flash().SetNotice(c.L("notice_account_activated"))
	c.Redirect("/login")
}

// AccountActivationEmail は account#activation_email（アクティベーションメールの再送）。
func (a *App) AccountActivationEmail(c *Req) {
	s := c.Session()
	if s != nil && s.Has("registered_user_id") && a.Settings.String("self_registration") == "1" {
		id := s.GetInt("registered_user_id")
		s.Delete("registered_user_id")
		user, err := repository.GetUser(c.Ctx(), a.DB, id)
		if err == nil && user.Registered() {
			a.sendActivationEmail(c, user, user.Mail)
			return
		}
	}
	c.Redirect("/")
}
