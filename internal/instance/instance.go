// Package instance owns the central's bootstrap state: whether first-access
// onboarding finished, the GitHub sign-in settings, who may register, and the
// atomic promotion of the first administrator. Environment variables override
// what onboarding stored in central_settings.
package instance

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/zkingboos/verto/internal/auth"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/rbac"
	"github.com/zkingboos/verto/internal/store"
)

// Keys stored in central_settings.
const (
	KeySetupCompleted    = "setup_completed"
	KeyRegistrationMode  = "registration_mode"
	KeyPublicURL         = "public_url"
	KeyOAuthClientID     = "github_oauth_client_id"
	KeyOAuthClientSecret = "github_oauth_client_secret"
	KeySessionSecret     = "session_secret"
	KeyAppID             = "github_app_id"
	KeyAppInstallationID = "github_app_installation_id"
	KeyAppPrivateKey     = "github_app_private_key"
	KeySetupToken        = "setup_token"
)

var stateKeys = []string{
	KeySetupCompleted, KeyRegistrationMode, KeyPublicURL, KeyOAuthClientID, KeyOAuthClientSecret,
	KeySessionSecret, KeyAppID, KeyAppInstallationID, KeyAppPrivateKey, KeySetupToken,
}

// Registration modes.
const (
	RegistrationInviteOnly = "invite_only"
	RegistrationOpen       = "open"
)

// User statuses.
const (
	StatusActive   = "active"
	StatusDisabled = "disabled"
)

// Reasons a GitHub login is rejected.
var (
	ErrNotInvited = errors.New("this instance is invite-only and the account has no invitation")
	ErrDisabled   = errors.New("this account is disabled")
	// ErrSetupLocked: the first administrator must enter the setup token.
	ErrSetupLocked = errors.New("the setup token is required to create the first administrator")
)

// Gate is what the UI requires from a request right now.
type Gate int

const (
	GateOpen       Gate = iota // authentication disabled (development)
	GateOnboarding             // fresh instance: only /onboarding is served
	GateLogin                  // GitHub session required
	GateLocked                 // set up, but sign-in settings are missing
)

// State is the effective bootstrap state for one request.
type State struct {
	Gate           Gate
	SetupCompleted bool
	HasSuperAdmin  bool
	// OnboardingOpen is true while first-access setup may run: the instance
	// has no administrator yet and was not started in open mode.
	OnboardingOpen bool
	// Unlocked is set per request once the setup token was entered.
	Unlocked         bool
	setupToken       string
	RegistrationMode string

	PublicURL        string
	PublicURLFromEnv bool

	OAuthClientID    string
	OAuthSecretSet   bool
	OAuthFromEnv     bool
	AppID            string
	AppInstallation  string
	AppPrivateKeySet bool
	AppFromEnv       bool

	// Auth signs sessions and talks to GitHub with the effective settings.
	Auth *auth.Service
}

// NeedsSetup reports whether the first administrator is still to be created.
func (s State) NeedsSetup() bool { return !s.SetupCompleted && !s.HasSuperAdmin }

// Service resolves and changes the bootstrap state.
type Service struct {
	q   *store.Queries
	cfg config.Config
}

func New(q *store.Queries, cfg config.Config) *Service { return &Service{q: q, cfg: cfg} }

func (s *Service) settings(ctx context.Context) (map[string]string, error) {
	rows, err := s.q.ListSettingsByKeys(ctx, stateKeys)
	if err != nil {
		return nil, fmt.Errorf("load instance settings: %w", err)
	}
	m := make(map[string]string, len(rows))
	for _, r := range rows {
		m[r.Key] = r.Value
	}
	return m, nil
}

// Load resolves the current state. Callers must fail closed on error.
func (s *Service) Load(ctx context.Context) (State, error) {
	db, err := s.settings(ctx)
	if err != nil {
		return State{}, err
	}
	st := State{
		SetupCompleted:   db[KeySetupCompleted] == "true",
		RegistrationMode: RegistrationInviteOnly,
	}
	if db[KeyRegistrationMode] == RegistrationOpen {
		st.RegistrationMode = RegistrationOpen
	}
	if st.HasSuperAdmin, err = s.q.HasSuperAdmin(ctx); err != nil {
		return State{}, fmt.Errorf("check super admin: %w", err)
	}

	st.OnboardingOpen = s.autoMode() && st.NeedsSetup()
	if st.OnboardingOpen {
		if st.setupToken, err = s.ensureSetupToken(ctx, db[KeySetupToken]); err != nil {
			return State{}, err
		}
	}

	st.PublicURL = strings.TrimRight(strings.TrimSpace(s.cfg.PublicURL), "/")
	st.PublicURLFromEnv = st.PublicURL != ""
	if !st.PublicURLFromEnv {
		st.PublicURL = db[KeyPublicURL]
	}

	// The client id and secret always come from the same place.
	clientID, clientSecret := s.cfg.GitHubOAuthClientID, s.cfg.GitHubOAuthClientSecret
	st.OAuthFromEnv = clientID != "" && clientSecret != ""
	redirect := s.cfg.GitHubOAuthRedirectURL
	if !st.OAuthFromEnv {
		clientID, clientSecret = db[KeyOAuthClientID], db[KeyOAuthClientSecret]
		if redirect == "" && st.PublicURL != "" {
			redirect = CallbackURL(st.PublicURL)
		}
	}
	st.OAuthClientID, st.OAuthSecretSet = clientID, clientSecret != ""

	sessionSecret := s.cfg.AuthSecret
	if sessionSecret == "" {
		sessionSecret = db[KeySessionSecret]
		if sessionSecret == "" && s.autoMode() && clientID != "" && clientSecret != "" {
			if sessionSecret, err = s.ensureSessionSecret(ctx); err != nil {
				return State{}, err
			}
		}
	}

	st.AppFromEnv = s.cfg.GitHubAppID != 0 || s.cfg.GitHubToken != ""
	if s.cfg.GitHubAppID != 0 {
		st.AppID = strconv.FormatInt(s.cfg.GitHubAppID, 10)
		st.AppPrivateKeySet = s.cfg.GitHubAppPrivateKeyFile != ""
	} else if !st.AppFromEnv {
		st.AppID, st.AppInstallation = db[KeyAppID], db[KeyAppInstallationID]
		st.AppPrivateKeySet = db[KeyAppPrivateKey] != ""
	}

	st.Auth = auth.NewService(auth.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		OAuthURL:     s.cfg.GitHubOAuthURL,
		APIURL:       s.cfg.GitHubAPIURL,
		RedirectURL:  redirect,
		Secret:       sessionSecret,
		AllowedOrgs:  strings.Split(s.cfg.GitHubAllowedOrgs, ","),
	})
	st.Gate, err = s.gate(ctx, st)
	return st, err
}

func (s *Service) autoMode() bool {
	return s.cfg.AuthMode != config.AuthModeUnset && s.cfg.AuthMode != config.AuthModeOpen
}

func (s *Service) gate(ctx context.Context, st State) (Gate, error) {
	if s.cfg.AuthMode == config.AuthModeOpen {
		return GateOpen, nil
	}
	if !s.autoMode() {
		// Embedded servers that never chose a mode: credentials decide.
		if st.Auth.Enabled() {
			return GateLogin, nil
		}
		return GateOpen, nil
	}
	switch {
	case st.Auth.Enabled() && !st.NeedsSetup():
		return GateLogin, nil
	case st.Auth.Enabled():
		return GateOnboarding, nil
	case !st.NeedsSetup():
		return GateLocked, nil
	}
	// No sign-in configured and nobody set the instance up. Installations
	// that already hold data predate onboarding and stay open as before.
	hasData, err := s.q.HasInstanceData(ctx)
	if err != nil {
		return GateLocked, fmt.Errorf("check instance data: %w", err)
	}
	if hasData {
		return GateOpen, nil
	}
	return GateOnboarding, nil
}

// CallbackURL is the OAuth callback to register on GitHub for a public URL.
func CallbackURL(publicURL string) string {
	return strings.TrimRight(publicURL, "/") + "/oauth/callback"
}

func (s *Service) ensureSessionSecret(ctx context.Context) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	// Another replica may win the insert; always use the stored value.
	if err := s.q.InsertSettingIfAbsent(ctx, store.InsertSettingIfAbsentParams{
		Key: KeySessionSecret, Value: hex.EncodeToString(b),
	}); err != nil {
		return "", fmt.Errorf("store session secret: %w", err)
	}
	return s.q.GetSetting(ctx, KeySessionSecret)
}

// GitHubSettings is the sign-in form. Empty secrets keep the stored value.
type GitHubSettings struct {
	PublicURL         string
	ClientID          string
	ClientSecret      string
	AppID             string
	AppInstallationID string
	AppPrivateKey     string
}

// ValidationError is a user-correctable form problem.
type ValidationError struct{ Msg string }

func (e ValidationError) Error() string { return e.Msg }

// NormalizePublicURL validates an external base URL ("https://host[:port]").
func NormalizePublicURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", ValidationError{"Public URL must look like https://verto.example.com, without a path"}
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}

// SaveGitHub validates and stores the sign-in (and optional GitHub App)
// settings. Values provided by the environment are left alone.
func (s *Service) SaveGitHub(ctx context.Context, in GitHubSettings) error {
	db, err := s.settings(ctx)
	if err != nil {
		return err
	}
	set := map[string]string{}
	if s.cfg.PublicURL == "" {
		if set[KeyPublicURL], err = NormalizePublicURL(in.PublicURL); err != nil {
			return err
		}
	}
	if s.cfg.GitHubOAuthClientID == "" || s.cfg.GitHubOAuthClientSecret == "" {
		clientID, secret := strings.TrimSpace(in.ClientID), strings.TrimSpace(in.ClientSecret)
		if clientID == "" {
			return ValidationError{"GitHub OAuth client ID is required"}
		}
		if secret == "" && (db[KeyOAuthClientSecret] == "" || clientID != db[KeyOAuthClientID]) {
			return ValidationError{"GitHub OAuth client secret is required"}
		}
		set[KeyOAuthClientID] = clientID
		if secret != "" {
			set[KeyOAuthClientSecret] = secret
		}
	}
	if s.cfg.GitHubAppID == 0 && s.cfg.GitHubToken == "" {
		if err := s.appSettings(in, db, set); err != nil {
			return err
		}
	}
	if _, err := s.ensureSessionSecret(ctx); err != nil {
		return err
	}
	return s.q.InTx(ctx, func(q *store.Queries) error {
		for k, v := range set {
			if v == "" {
				err = q.DeleteSetting(ctx, k)
			} else {
				err = q.UpsertSetting(ctx, store.UpsertSettingParams{Key: k, Value: v})
			}
			if err != nil {
				return fmt.Errorf("store %s: %w", k, err)
			}
		}
		return nil
	})
}

func (s *Service) appSettings(in GitHubSettings, db, set map[string]string) error {
	appID, installID := strings.TrimSpace(in.AppID), strings.TrimSpace(in.AppInstallationID)
	key := strings.TrimSpace(in.AppPrivateKey)
	if appID == "" {
		if key != "" || installID != "" {
			return ValidationError{"GitHub App ID is required with the other GitHub App settings"}
		}
		// Clearing the App ID removes the App.
		set[KeyAppID], set[KeyAppInstallationID], set[KeyAppPrivateKey] = "", "", ""
		return nil
	}
	if key == "" {
		key = db[KeyAppPrivateKey]
	}
	if _, err := appTokenSource(appID, installID, key, s.cfg.GitHubAPIURL); err != nil {
		return ValidationError{"GitHub App settings are invalid: check the App ID, the installation ID and the RSA private key (PEM)"}
	}
	set[KeyAppID], set[KeyAppInstallationID], set[KeyAppPrivateKey] = appID, installID, key
	return nil
}

func appTokenSource(appID, installID, key, apiURL string) (*deploy.GitHubAppTokenSource, error) {
	id, err := strconv.ParseInt(appID, 10, 64)
	if err != nil {
		return nil, err
	}
	var inst int64
	if installID != "" {
		if inst, err = strconv.ParseInt(installID, 10, 64); err != nil {
			return nil, err
		}
	}
	return deploy.NewGitHubAppTokenSource(id, inst, []byte(key), apiURL, nil)
}

// SetRegistrationMode switches between invite-only and open registration.
func (s *Service) SetRegistrationMode(ctx context.Context, mode string) error {
	if mode != RegistrationInviteOnly && mode != RegistrationOpen {
		return ValidationError{"registration mode must be invite_only or open"}
	}
	return s.q.UpsertSetting(ctx, store.UpsertSettingParams{Key: KeyRegistrationMode, Value: mode})
}

// Login is the outcome of an accepted GitHub login.
type Login struct {
	User store.User
	// Bootstrapped is true when this login created the first administrator.
	Bootstrapped bool
}

// CompleteLogin decides whether a GitHub account may use the instance and
// records it. On an instance that was never set up, exactly one account wins
// the super-admin role: the check and the write share a transaction that
// holds an advisory lock across all replicas. mayBootstrap tells whether this
// browser is allowed to claim that role.
func (s *Service) CompleteLogin(ctx context.Context, gh auth.User, mayBootstrap bool) (Login, error) {
	var out Login
	err := s.q.InTx(ctx, func(q *store.Queries) error {
		if err := q.LockUserAdministration(ctx); err != nil {
			return fmt.Errorf("lock user administration: %w", err)
		}
		existing, err := q.GetUserByGitHubID(ctx, gh.GitHubID)
		known := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("load user: %w", err)
		}
		if known && existing.Status != StatusActive {
			return ErrDisabled
		}
		hasAdmin, err := q.HasSuperAdmin(ctx)
		if err != nil {
			return fmt.Errorf("check super admin: %w", err)
		}
		done, err := q.GetSetting(ctx, KeySetupCompleted)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("check setup: %w", err)
		}
		bootstrap := !hasAdmin && done != "true"
		if bootstrap && !mayBootstrap {
			return ErrSetupLocked
		}

		var invitation *store.UserInvitation
		if !bootstrap && !known {
			inv, err := q.FindPendingInvitation(ctx, gh.GitHubID)
			switch {
			case err == nil:
				invitation = &inv
			case !errors.Is(err, pgx.ErrNoRows):
				return fmt.Errorf("find invitation: %w", err)
			default:
				mode, err := q.GetSetting(ctx, KeyRegistrationMode)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return fmt.Errorf("check registration mode: %w", err)
				}
				if mode != RegistrationOpen {
					return ErrNotInvited
				}
			}
		}

		user, err := q.UpsertUser(ctx, store.UpsertUserParams{GithubID: gh.GitHubID, Login: gh.Login, AvatarUrl: gh.AvatarURL})
		if err != nil {
			return fmt.Errorf("upsert user: %w", err)
		}
		if bootstrap {
			if err := q.SetUserSuperAdmin(ctx, store.SetUserSuperAdminParams{ID: user.ID, IsSuperAdmin: true}); err != nil {
				return fmt.Errorf("promote first admin: %w", err)
			}
			if err := q.UpsertSetting(ctx, store.UpsertSettingParams{Key: KeySetupCompleted, Value: "true"}); err != nil {
				return fmt.Errorf("complete setup: %w", err)
			}
			if err := q.DeleteSetting(ctx, KeySetupToken); err != nil {
				return fmt.Errorf("discard setup token: %w", err)
			}
			user.IsSuperAdmin = true
		}
		if invitation != nil {
			if err := q.TransferInvitationGrants(ctx, store.TransferInvitationGrantsParams{UserID: user.ID, InvitationID: invitation.ID}); err != nil {
				return fmt.Errorf("apply invitation grants: %w", err)
			}
			if err := q.AcceptInvitation(ctx, store.AcceptInvitationParams{ID: invitation.ID, AcceptedBy: user.ID}); err != nil {
				return fmt.Errorf("accept invitation: %w", err)
			}
		}
		out = Login{User: user, Bootstrapped: bootstrap}
		return nil
	})
	return out, err
}

// ErrUnknownUser means the session's account does not exist here.
var ErrUnknownUser = errors.New("unknown user")

// Subject loads the user's current status and grants, so revoking access
// takes effect on the next request rather than when the session expires.
func (s *Service) Subject(ctx context.Context, githubID int64) (rbac.Subject, store.User, error) {
	u, err := s.q.GetUserByGitHubID(ctx, githubID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return rbac.Subject{}, store.User{}, ErrUnknownUser
		}
		return rbac.Subject{}, store.User{}, fmt.Errorf("load user: %w", err)
	}
	if u.Status != StatusActive {
		return rbac.Subject{}, store.User{}, ErrDisabled
	}
	sub := rbac.Subject{UserID: u.ID, Login: u.Login, SuperAdmin: u.IsSuperAdmin}
	if sub.SuperAdmin {
		return sub, u, nil
	}
	rows, err := s.q.ListGrantsForUser(ctx, u.ID)
	if err != nil {
		return rbac.Subject{}, store.User{}, fmt.Errorf("load grants: %w", err)
	}
	for _, g := range rows {
		sub.Grants = append(sub.Grants, rbac.Grant{
			Permission: g.Permission, Scope: g.Scope, WorkspaceID: g.WorkspaceRef, AppID: g.AppID,
		})
	}
	return sub, u, nil
}

type stateKey struct{}

// WithState stores the request's instance state.
func WithState(ctx context.Context, st State) context.Context {
	return context.WithValue(ctx, stateKey{}, st)
}

// StateFrom returns the request's instance state.
func StateFrom(ctx context.Context) (State, bool) {
	st, ok := ctx.Value(stateKey{}).(State)
	return st, ok
}
