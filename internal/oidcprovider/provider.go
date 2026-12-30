package oidcprovider

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-jose/go-jose/v4"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"
)

const (
	PathDiscovery  = "/.well-known/openid-configuration"
	PathAuthorize  = "/oauth/authorize"
	PathCallback   = "/oauth/authorize/callback"
	PathGrant      = "/oauth/token"
	PathUserInfo   = "/oauth/userinfo"
	PathIntrospect = "/oauth/introspect"
	PathRevoke     = "/oauth/revoke"
	PathKeys       = "/oauth/keys"
	PathEndSession = "/oauth/end_session"
)

type Provider struct {
	config   Config
	clients  map[string]ClientConfig
	storage  *storageAdapter
	provider *op.Provider
}

func New(cfg Config) (*Provider, error) {
	if err := cfg.validateAndNormalize(); err != nil {
		return nil, err
	}
	clients := make(map[string]ClientConfig, len(cfg.Clients))
	for _, client := range cfg.Clients {
		clients[client.ID] = client
	}
	adapter := &storageAdapter{
		config:  cfg,
		clients: clients,
	}
	opConfig := &op.Config{
		CryptoKey:                cfg.CryptoKey,
		DefaultLogoutRedirectURI: cfg.DefaultLogoutRedirectURL,
		CodeMethodS256:           true,
		AuthMethodPost:           false,
		AuthMethodPrivateKeyJWT:  false,
		GrantTypeRefreshToken:    true,
		SupportedScopes:          []string{ScopeOpenID, ScopeEmail, ScopeProfile, ScopeOfflineAccess, ScopeProducts},
		SupportedClaims:          []string{"sub", "email", "email_verified", "preferred_username", "entitlements"},
	}
	opts := []op.Option{
		op.WithCORSOptions(nil),
		op.WithCrypto(op.NewAES256GCMCrypto(cfg.CryptoKey, cfg.SigningKeyID)),
		op.WithCustomEndpoints(
			op.NewEndpoint(strings.TrimPrefix(PathAuthorize, "/")),
			op.NewEndpoint(strings.TrimPrefix(PathGrant, "/")),
			op.NewEndpoint(strings.TrimPrefix(PathUserInfo, "/")),
			op.NewEndpoint(strings.TrimPrefix(PathRevoke, "/")),
			op.NewEndpoint(strings.TrimPrefix(PathEndSession, "/")),
			op.NewEndpoint(strings.TrimPrefix(PathKeys, "/")),
		),
		op.WithCustomIntrospectionEndpoint(op.NewEndpoint(strings.TrimPrefix(PathIntrospect, "/"))),
		op.WithAccessTokenVerifierOpts(op.WithSupportedAccessTokenSigningAlgorithms(string(jose.EdDSA))),
		op.WithIDTokenHintVerifierOpts(op.WithSupportedIDTokenHintSigningAlgorithms(string(jose.EdDSA))),
	}
	if cfg.AllowInsecureLoopback {
		opts = append(opts, op.WithAllowInsecure())
	}
	inner, err := op.NewProvider(opConfig, adapter, op.StaticIssuer(cfg.Issuer), opts...)
	if err != nil {
		return nil, err
	}
	return &Provider{
		config:   cfg,
		clients:  clients,
		storage:  adapter,
		provider: inner,
	}, nil
}

func (p *Provider) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == PathDiscovery {
			p.serveDiscovery(w)
			return
		}
		p.provider.ServeHTTP(w, r)
	})
}

func (p *Provider) serveDiscovery(w http.ResponseWriter) {
	doc := map[string]any{
		"issuer":                                p.config.Issuer,
		"authorization_endpoint":                p.config.Issuer + PathAuthorize,
		"token_endpoint":                        p.config.Issuer + PathGrant,
		"userinfo_endpoint":                     p.config.Issuer + PathUserInfo,
		"introspection_endpoint":                p.config.Issuer + PathIntrospect,
		"revocation_endpoint":                   p.config.Issuer + PathRevoke,
		"end_session_endpoint":                  p.config.Issuer + PathEndSession,
		"jwks_uri":                              p.config.Issuer + PathKeys,
		"scopes_supported":                      []string{ScopeOpenID, ScopeEmail, ScopeProfile, ScopeOfflineAccess, ScopeProducts},
		"response_types_supported":              []string{string(oidc.ResponseTypeCode)},
		"grant_types_supported":                 []string{string(oidc.GrantTypeCode), string(oidc.GrantTypeRefreshToken)},
		"subject_types_supported":               []string{"pairwise"},
		"id_token_signing_alg_values_supported": []string{string(jose.EdDSA)},
		"code_challenge_methods_supported":      []string{string(oidc.CodeChallengeMethodS256)},
		"token_endpoint_auth_methods_supported": []string{string(oidc.AuthMethodBasic), string(oidc.AuthMethodNone)},
		"claims_supported":                      []string{"sub", "iss", "aud", "exp", "iat", "auth_time", "nonce", "email", "email_verified", "preferred_username", "entitlements"},
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(doc)
}

func (p *Provider) Issuer() string {
	return p.config.Issuer
}

func (p *Provider) ApproveAuthRequest(ctx context.Context, id, accountID, sessionID string, securityGeneration int64, authTime time.Time) (string, error) {
	record, err := p.PendingAuthRequest(ctx, id)
	if err != nil {
		return "", err
	}
	if record.NeedsSignIn(authTime) {
		return "", ErrSignInRequired
	}
	now := p.config.Now()
	if _, err := p.config.Backend.ApproveAuthRequest(ctx, id, accountID, sessionID, securityGeneration, authTime, now); err != nil {
		return "", err
	}
	return p.CallbackURL(ctx, id), nil
}

func (p *Provider) CallbackURL(ctx context.Context, id string) string {
	return op.AuthCallbackURL(p.provider)(ctx, id)
}

func (p *Provider) VerifyCallbackOwner(ctx context.Context, id, accountID, sessionID string, securityGeneration int64) error {
	return p.config.Backend.VerifyCallbackSession(ctx, id, accountID, sessionID, securityGeneration, p.config.Now())
}

func (p *Provider) PendingAuthRequest(ctx context.Context, id string) (AuthRequestRecord, error) {
	record, err := p.config.Backend.GetAuthRequestByID(ctx, id, p.config.Now())
	if err != nil {
		return AuthRequestRecord{}, err
	}
	if record.Done || record.CodeRedeemed || record.ReplayDetected {
		return AuthRequestRecord{}, ErrAuthRequestNotFound
	}
	record.RequestedAt = record.ExpiresAt.Add(-p.config.AuthRequestTTL)
	return record, nil
}

type VerifiedAccessToken struct {
	TokenID            string
	AccountID          string
	SecurityGeneration int64
	Subject            string
	ClientID           string
	Audience           []string
	AuthTime           time.Time
	ExpiresAt          time.Time
	Entitlements       []string
}

func (p *Provider) VerifyAccessToken(ctx context.Context, rawToken, expectedAudience string) (VerifiedAccessToken, error) {
	if strings.TrimSpace(rawToken) == "" || strings.TrimSpace(expectedAudience) == "" {
		return VerifiedAccessToken{}, ErrInvalidToken
	}
	verifier := op.NewAccessTokenVerifier(p.config.Issuer, &staticKeySet{
		keyID:  p.config.SigningKeyID,
		public: p.config.SigningKey.Public().(ed25519.PublicKey),
	}, op.WithSupportedAccessTokenSigningAlgorithms(string(jose.EdDSA)))
	claims, err := op.VerifyAccessToken[*oidc.AccessTokenClaims](ctx, rawToken, verifier)
	if err != nil {
		return VerifiedAccessToken{}, ErrInvalidToken
	}
	if claims.Issuer != p.config.Issuer {
		return VerifiedAccessToken{}, ErrInvalidToken
	}
	if !slices.Contains(claims.Audience, expectedAudience) {
		return VerifiedAccessToken{}, ErrInvalidToken
	}
	now := p.config.Now()
	if !claims.GetExpiration().After(now) {
		return VerifiedAccessToken{}, ErrInvalidToken
	}
	token, snapshot, err := p.config.Backend.LookupActiveAccessToken(ctx, claims.JWTID, now)
	if err != nil {
		return VerifiedAccessToken{}, ErrInvalidToken
	}
	if token.ClientID != expectedAudience {
		return VerifiedAccessToken{}, ErrInvalidToken
	}
	expectedSub := PairwiseSubject(p.config.SubjectPepper, token.ClientID, snapshot.ID)
	if claims.Subject != expectedSub {
		return VerifiedAccessToken{}, ErrInvalidToken
	}
	result := VerifiedAccessToken{
		TokenID:            claims.JWTID,
		AccountID:          snapshot.ID,
		SecurityGeneration: token.SecurityGeneration,
		Subject:            claims.Subject,
		ClientID:           token.ClientID,
		Audience:           claims.Audience,
		AuthTime:           token.AuthTime,
		ExpiresAt:          claims.GetExpiration(),
	}
	if hasScope(token.Scopes, ScopeProducts) {
		result.Entitlements = snapshot.ActiveProducts
	}
	return result, nil
}

type staticKeySet struct {
	keyID  string
	public ed25519.PublicKey
}

func (k *staticKeySet) VerifySignature(_ context.Context, jws *jose.JSONWebSignature) ([]byte, error) {
	if len(jws.Signatures) != 1 || jws.Signatures[0].Header.KeyID != k.keyID {
		return nil, ErrInvalidToken
	}
	if jws.Signatures[0].Header.Algorithm != string(jose.EdDSA) {
		return nil, ErrInvalidToken
	}
	return jws.Verify(k.public)
}

type signingKeyAdapter struct {
	id  string
	key ed25519.PrivateKey
}

func (k signingKeyAdapter) SignatureAlgorithm() jose.SignatureAlgorithm { return jose.EdDSA }
func (k signingKeyAdapter) Key() any                                    { return k.key }
func (k signingKeyAdapter) ID() string                                  { return k.id }

type publicKeyAdapter struct {
	id  string
	key ed25519.PublicKey
}

func (k publicKeyAdapter) ID() string                         { return k.id }
func (k publicKeyAdapter) Algorithm() jose.SignatureAlgorithm { return jose.EdDSA }
func (k publicKeyAdapter) Use() string                        { return "sig" }
func (k publicKeyAdapter) Key() any                           { return k.key }

type clientAdapter struct {
	cfg          ClientConfig
	loginBaseURL string
	callbackURL  string
	devMode      bool
	signedIn     *signedInBrowser
}

func (c clientAdapter) GetID() string                       { return c.cfg.ID }
func (c clientAdapter) RedirectURIs() []string              { return c.cfg.RedirectURIs }
func (c clientAdapter) PostLogoutRedirectURIs() []string    { return c.cfg.PostLogoutRedirectURIs }
func (c clientAdapter) ApplicationType() op.ApplicationType { return op.ApplicationTypeWeb }
func (c clientAdapter) AuthMethod() oidc.AuthMethod         { return authMethodForClient(c.cfg) }
func (c clientAdapter) ResponseTypes() []oidc.ResponseType {
	return []oidc.ResponseType{oidc.ResponseTypeCode}
}
func (c clientAdapter) GrantTypes() []oidc.GrantType {
	return []oidc.GrantType{oidc.GrantTypeCode, oidc.GrantTypeRefreshToken}
}
func (c clientAdapter) LoginURL(id string) string {
	if c.signedIn != nil && c.signedIn.approvedID != "" && c.signedIn.approvedID == id {
		return c.callbackURL + "?id=" + url.QueryEscape(id)
	}
	return c.loginBaseURL + "?id=" + url.QueryEscape(id)
}
func (c clientAdapter) AccessTokenType() op.AccessTokenType { return op.AccessTokenTypeJWT }
func (c clientAdapter) IDTokenLifetime() time.Duration      { return c.cfg.IDTokenTTL }
func (c clientAdapter) DevMode() bool                       { return c.devMode }
func (c clientAdapter) RestrictAdditionalIdTokenScopes() func(scopes []string) []string {
	return func(scopes []string) []string { return normalizeScopes(scopes, c.cfg.AllowedScopes) }
}
func (c clientAdapter) RestrictAdditionalAccessTokenScopes() func(scopes []string) []string {
	return func(scopes []string) []string { return normalizeScopes(scopes, c.cfg.AllowedScopes) }
}
func (c clientAdapter) IsScopeAllowed(scope string) bool {
	return slices.Contains(c.cfg.AllowedScopes, scope)
}
func (c clientAdapter) IDTokenUserinfoClaimsAssertion() bool { return true }
func (c clientAdapter) ClockSkew() time.Duration             { return 0 }

type authRequestAdapter struct {
	record  AuthRequestRecord
	subject string
}

func (a *authRequestAdapter) GetID() string          { return a.record.ID }
func (a *authRequestAdapter) GetACR() string         { return "" }
func (a *authRequestAdapter) GetAMR() []string       { return []string{"pwd"} }
func (a *authRequestAdapter) GetAudience() []string  { return []string{a.record.ClientID} }
func (a *authRequestAdapter) GetAuthTime() time.Time { return a.record.AuthTime }
func (a *authRequestAdapter) GetClientID() string    { return a.record.ClientID }
func (a *authRequestAdapter) GetCodeChallenge() *oidc.CodeChallenge {
	return &oidc.CodeChallenge{
		Challenge: a.record.CodeChallenge,
		Method:    oidc.CodeChallengeMethod(a.record.CodeChallengeMethod),
	}
}
func (a *authRequestAdapter) GetNonce() string                   { return a.record.Nonce }
func (a *authRequestAdapter) GetRedirectURI() string             { return a.record.RedirectURI }
func (a *authRequestAdapter) GetResponseType() oidc.ResponseType { return oidc.ResponseTypeCode }
func (a *authRequestAdapter) GetResponseMode() oidc.ResponseMode { return oidc.ResponseModeQuery }
func (a *authRequestAdapter) GetScopes() []string                { return a.record.Scopes }
func (a *authRequestAdapter) GetState() string                   { return a.record.State }
func (a *authRequestAdapter) GetSubject() string                 { return a.subject }
func (a *authRequestAdapter) Done() bool                         { return a.record.Done }

type refreshTokenRequestAdapter struct {
	record        RefreshTokenRecord
	subject       string
	currentScopes []string
}

func (r *refreshTokenRequestAdapter) GetAMR() []string       { return []string{"pwd"} }
func (r *refreshTokenRequestAdapter) GetAudience() []string  { return []string{r.record.ClientID} }
func (r *refreshTokenRequestAdapter) GetAuthTime() time.Time { return r.record.AuthTime }
func (r *refreshTokenRequestAdapter) GetClientID() string    { return r.record.ClientID }
func (r *refreshTokenRequestAdapter) GetScopes() []string {
	if len(r.currentScopes) > 0 {
		return r.currentScopes
	}
	return r.record.Scopes
}
func (r *refreshTokenRequestAdapter) GetSubject() string { return r.subject }
func (r *refreshTokenRequestAdapter) SetCurrentScopes(scopes []string) {
	r.currentScopes = slices.Clone(scopes)
}

type storageAdapter struct {
	config  Config
	clients map[string]ClientConfig
}

var (
	_ op.Storage                        = (*storageAdapter)(nil)
	_ op.CanSetUserinfoFromRequest      = (*storageAdapter)(nil)
	_ op.CanGetPrivateClaimsFromRequest = (*storageAdapter)(nil)
)

func (s *storageAdapter) Health(ctx context.Context) error {
	return s.config.Backend.Ping(ctx)
}

func (s *storageAdapter) CreateAuthRequest(ctx context.Context, req *oidc.AuthRequest, _ string) (op.AuthRequest, error) {
	client, ok := s.clients[req.ClientID]
	if !ok {
		return nil, oidc.ErrInvalidClient()
	}
	if !slices.Contains(client.RedirectURIs, req.RedirectURI) {
		return nil, oidc.ErrInvalidRequestRedirectURI()
	}
	if req.ResponseType != oidc.ResponseTypeCode {
		return nil, oidc.ErrInvalidRequest().WithDescription("unsupported response type")
	}
	if req.CodeChallengeMethod != oidc.CodeChallengeMethodS256 || !s256ChallengePattern.MatchString(req.CodeChallenge) {
		return nil, oidc.ErrInvalidRequest().WithDescription("PKCE with S256 is required")
	}
	if req.State == "" || len(req.State) > maxAuthParamBytes {
		return nil, oidc.ErrInvalidRequest().WithDescription("state is required")
	}
	if req.Nonce == "" || len(req.Nonce) > maxAuthParamBytes {
		return nil, oidc.ErrInvalidRequest().WithDescription("nonce is required")
	}
	scopes := normalizeScopes(req.Scopes, client.AllowedScopes)
	if !hasScope(scopes, ScopeOpenID) {
		return nil, oidc.ErrInvalidScope().WithDescription("openid scope is required")
	}
	id, err := randomID(24)
	if err != nil {
		return nil, err
	}
	switch {
	case slices.Contains(req.Prompt, oidc.PromptLogin):
		id = signInRequestPrefix + id
	case asksForAPerson(req):
		id = confirmRequestPrefix + id
	}
	now := s.config.Now()
	record := AuthRequestRecord{
		ID:                  id,
		ClientID:            client.ID,
		RedirectURI:         req.RedirectURI,
		State:               req.State,
		Nonce:               req.Nonce,
		Scopes:              scopes,
		CodeChallenge:       req.CodeChallenge,
		CodeChallengeMethod: string(oidc.CodeChallengeMethodS256),
		ExpiresAt:           now.Add(s.config.AuthRequestTTL),
	}
	if err := s.config.Backend.CreateAuthRequest(ctx, record); err != nil {
		return nil, err
	}
	s.approveSignedInBrowser(ctx, record)
	return &authRequestAdapter{record: record}, nil
}

type signedInBrowserKey struct{}

type SignedInBrowser struct {
	ClientID           string
	AccountID          string
	SessionID          string
	SecurityGeneration int64
	AuthTime           time.Time
	OnFirstApproval    func(context.Context)
}

type signedInBrowser struct {
	SignedInBrowser
	approvedID string
}

func WithSignedInBrowser(ctx context.Context, browser SignedInBrowser) context.Context {
	if browser.ClientID == "" || browser.AccountID == "" || browser.SessionID == "" {
		return ctx
	}
	return context.WithValue(ctx, signedInBrowserKey{}, &signedInBrowser{SignedInBrowser: browser})
}

func signedInBrowserFor(ctx context.Context, clientID string) *signedInBrowser {
	browser, ok := ctx.Value(signedInBrowserKey{}).(*signedInBrowser)
	if !ok || browser.ClientID != clientID {
		return nil
	}
	return browser
}

func (s *storageAdapter) approveSignedInBrowser(ctx context.Context, record AuthRequestRecord) {
	browser := signedInBrowserFor(ctx, record.ClientID)
	if browser == nil || record.NeedsConfirmation() {
		return
	}
	now := s.config.Now()
	opened, err := s.config.Backend.SessionHasOpenedClient(ctx, browser.SessionID, record.ClientID)
	if err != nil {
		return
	}
	if _, err := s.config.Backend.ApproveAuthRequest(ctx, record.ID, browser.AccountID, browser.SessionID, browser.SecurityGeneration, browser.AuthTime, now); err != nil {
		return
	}
	browser.approvedID = record.ID
	if !opened && browser.OnFirstApproval != nil {
		browser.OnFirstApproval(ctx)
	}
}

const (
	confirmRequestPrefix = "confirm_"
	signInRequestPrefix  = confirmRequestPrefix + "sign_in_"
)

func (r AuthRequestRecord) NeedsConfirmation() bool {
	return strings.HasPrefix(r.ID, confirmRequestPrefix)
}

func AsksForSignIn(requestID string) bool {
	return strings.HasPrefix(requestID, signInRequestPrefix)
}

func (r AuthRequestRecord) NeedsSignIn(authenticatedAt time.Time) bool {
	return AsksForSignIn(r.ID) && !authenticatedAt.After(r.RequestedAt)
}

func asksForAPerson(req *oidc.AuthRequest) bool {
	return len(req.Prompt) > 0 || req.MaxAge != nil || req.IDTokenHint != "" || req.LoginHint != ""
}

func (s *storageAdapter) AuthRequestByID(ctx context.Context, id string) (op.AuthRequest, error) {
	record, err := s.config.Backend.GetAuthRequestByID(ctx, id, s.config.Now())
	if err != nil {
		return nil, err
	}
	return s.wrapAuthRequest(record), nil
}

func (s *storageAdapter) AuthRequestByCode(ctx context.Context, code string) (op.AuthRequest, error) {
	if code == "" {
		return nil, oidc.ErrInvalidGrant()
	}
	redemptionToken, err := randomID(24)
	if err != nil {
		return nil, err
	}
	record, replayed, err := s.config.Backend.LookupAuthRequestByCode(ctx, HashSecret(code), redemptionToken, s.config.Now())
	if err != nil {
		if replayed || errors.Is(err, ErrCodeReplayed) {
			return nil, oidc.ErrInvalidGrant().WithDescription("authorization code already used")
		}
		return nil, oidc.ErrInvalidGrant()
	}
	return s.wrapAuthRequest(record), nil
}

func (s *storageAdapter) SaveAuthCode(ctx context.Context, id string, code string) error {
	return s.config.Backend.SaveAuthCode(ctx, id, HashSecret(code), s.config.Now())
}

func (s *storageAdapter) DeleteAuthRequest(_ context.Context, _ string) error {
	return nil
}

func (s *storageAdapter) CreateAccessToken(ctx context.Context, request op.TokenRequest) (string, time.Time, error) {
	authReq, ok := request.(*authRequestAdapter)
	if !ok {
		return "", time.Time{}, oidc.ErrInvalidGrant()
	}
	client, exists := s.clients[authReq.record.ClientID]
	if !exists {
		return "", time.Time{}, oidc.ErrInvalidClient()
	}
	tokenID, err := randomID(24)
	if err != nil {
		return "", time.Time{}, err
	}
	familyID, err := randomID(24)
	if err != nil {
		return "", time.Time{}, err
	}
	now := s.config.Now()
	exp := now.Add(client.AccessTokenTTL)
	access := AccessTokenRecord{
		ID:                 tokenID,
		FamilyID:           familyID,
		AuthRequestID:      authReq.record.ID,
		AccountID:          authReq.record.AccountID,
		SessionID:          authReq.record.SessionID,
		ClientID:           client.ID,
		SecurityGeneration: authReq.record.SecurityGeneration,
		Scopes:             authReq.record.Scopes,
		ExpiresAt:          exp,
	}
	if err := s.config.Backend.RedeemAuthCodeAndIssueTokens(ctx, authReq.record.ID, authReq.record.RedemptionToken, access, nil, now); err != nil {
		return "", time.Time{}, oidc.ErrInvalidGrant()
	}
	return tokenID, exp, nil
}

func (s *storageAdapter) CreateAccessAndRefreshTokens(ctx context.Context, request op.TokenRequest, currentRefreshToken string) (string, string, time.Time, error) {
	now := s.config.Now()
	switch req := request.(type) {
	case *authRequestAdapter:
		client, exists := s.clients[req.record.ClientID]
		if !exists {
			return "", "", time.Time{}, oidc.ErrInvalidClient()
		}
		accessID, err := randomID(24)
		if err != nil {
			return "", "", time.Time{}, err
		}
		refreshID, err := randomID(24)
		if err != nil {
			return "", "", time.Time{}, err
		}
		familyID, err := randomID(24)
		if err != nil {
			return "", "", time.Time{}, err
		}
		rawRefresh, err := randomID(32)
		if err != nil {
			return "", "", time.Time{}, err
		}
		accessExp := now.Add(client.AccessTokenTTL)
		access := AccessTokenRecord{
			ID:                 accessID,
			FamilyID:           familyID,
			AuthRequestID:      req.record.ID,
			AccountID:          req.record.AccountID,
			SessionID:          req.record.SessionID,
			ClientID:           client.ID,
			SecurityGeneration: req.record.SecurityGeneration,
			Scopes:             req.record.Scopes,
			ExpiresAt:          accessExp,
		}
		refresh := &RefreshTokenRecord{
			ID:                 refreshID,
			FamilyID:           familyID,
			AuthRequestID:      req.record.ID,
			TokenHash:          HashSecret(rawRefresh),
			AccountID:          req.record.AccountID,
			SessionID:          req.record.SessionID,
			ClientID:           client.ID,
			SecurityGeneration: req.record.SecurityGeneration,
			Scopes:             req.record.Scopes,
			AuthTime:           req.record.AuthTime,
			ExpiresAt:          now.Add(client.RefreshTokenTTL),
			AbsoluteExpiresAt:  now.Add(client.AbsoluteRefreshTTL),
		}
		if err := s.config.Backend.RedeemAuthCodeAndIssueTokens(ctx, req.record.ID, req.record.RedemptionToken, access, refresh, now); err != nil {
			return "", "", time.Time{}, oidc.ErrInvalidGrant()
		}
		return accessID, rawRefresh, accessExp, nil

	case *refreshTokenRequestAdapter:
		if currentRefreshToken == "" {
			return "", "", time.Time{}, oidc.ErrInvalidGrant()
		}
		client, exists := s.clients[req.record.ClientID]
		if !exists {
			return "", "", time.Time{}, oidc.ErrInvalidClient()
		}
		accessID, err := randomID(24)
		if err != nil {
			return "", "", time.Time{}, err
		}
		refreshID, err := randomID(24)
		if err != nil {
			return "", "", time.Time{}, err
		}
		rawRefresh, err := randomID(32)
		if err != nil {
			return "", "", time.Time{}, err
		}
		scopes := req.GetScopes()
		accessExp := now.Add(client.AccessTokenTTL)
		nextRefresh := RefreshTokenRecord{
			ID:                 refreshID,
			FamilyID:           req.record.FamilyID,
			AuthRequestID:      req.record.AuthRequestID,
			TokenHash:          HashSecret(rawRefresh),
			AccountID:          req.record.AccountID,
			SessionID:          req.record.SessionID,
			ClientID:           client.ID,
			SecurityGeneration: req.record.SecurityGeneration,
			Scopes:             scopes,
			AuthTime:           req.record.AuthTime,
			ExpiresAt:          now.Add(client.RefreshTokenTTL),
			AbsoluteExpiresAt:  req.record.AbsoluteExpiresAt,
		}
		access := AccessTokenRecord{
			ID:                 accessID,
			FamilyID:           req.record.FamilyID,
			AuthRequestID:      req.record.AuthRequestID,
			AccountID:          req.record.AccountID,
			SessionID:          req.record.SessionID,
			ClientID:           client.ID,
			SecurityGeneration: req.record.SecurityGeneration,
			Scopes:             scopes,
			ExpiresAt:          accessExp,
		}
		if err := s.config.Backend.RotateRefreshTokenAndIssueAccess(ctx, HashSecret(currentRefreshToken), nextRefresh, access, now); err != nil {
			return "", "", time.Time{}, oidc.ErrInvalidGrant()
		}
		return accessID, rawRefresh, accessExp, nil

	default:
		return "", "", time.Time{}, oidc.ErrInvalidGrant()
	}
}

func (s *storageAdapter) TokenRequestByRefreshToken(ctx context.Context, refreshToken string) (op.RefreshTokenRequest, error) {
	if refreshToken == "" {
		return nil, oidc.ErrInvalidGrant()
	}
	record, reused, err := s.config.Backend.LookupRefreshToken(ctx, HashSecret(refreshToken), s.config.Now())
	if err != nil {
		if reused || errors.Is(err, ErrTokenReused) {
			return nil, oidc.ErrInvalidGrant().WithDescription("refresh token already rotated")
		}
		return nil, oidc.ErrInvalidGrant()
	}
	return &refreshTokenRequestAdapter{
		record:  record,
		subject: PairwiseSubject(s.config.SubjectPepper, record.ClientID, record.AccountID),
	}, nil
}

func (s *storageAdapter) TerminateSession(_ context.Context, _ string, _ string) error {
	return nil
}

type browserSessionKey struct{}

type browserSession struct {
	accountID string
	end       func(context.Context) error
}

func WithBrowserSession(ctx context.Context, accountID string, end func(context.Context) error) context.Context {
	if accountID == "" || end == nil {
		return ctx
	}
	return context.WithValue(ctx, browserSessionKey{}, browserSession{accountID: accountID, end: end})
}

func (s *storageAdapter) TerminateSessionFromRequest(ctx context.Context, request *op.EndSessionRequest) (string, error) {
	if request == nil {
		return "", oidc.ErrInvalidRequest()
	}
	if request.UserID == "" || request.ClientID == "" || request.IDTokenHintClaims == nil {
		return request.RedirectURI, nil
	}
	if _, known := s.clients[request.ClientID]; !known {
		return request.RedirectURI, nil
	}
	session, ok := ctx.Value(browserSessionKey{}).(browserSession)
	if !ok {
		return request.RedirectURI, nil
	}
	expected := PairwiseSubject(s.config.SubjectPepper, request.ClientID, session.accountID)
	if subtle.ConstantTimeCompare([]byte(expected), []byte(request.UserID)) != 1 {
		return request.RedirectURI, nil
	}
	if err := session.end(ctx); err != nil {
		return "", err
	}
	return request.RedirectURI, nil
}

func (s *storageAdapter) RevokeToken(ctx context.Context, tokenOrTokenID string, userID string, clientID string) *oidc.Error {
	var err error
	if userID == "" {
		err = s.config.Backend.RevokeToken(ctx, clientID, "", HashSecret(tokenOrTokenID), s.config.Now())
	} else {
		if !utf8.ValidString(tokenOrTokenID) {
			return nil
		}
		err = s.config.Backend.RevokeToken(ctx, clientID, tokenOrTokenID, nil, s.config.Now())
	}
	if err != nil {
		return oidc.ErrServerError()
	}
	return nil
}

func (s *storageAdapter) GetRefreshTokenInfo(ctx context.Context, clientID string, token string) (string, string, error) {
	record, _, err := s.config.Backend.LookupRefreshToken(ctx, HashSecret(token), s.config.Now())
	if err != nil || record.ClientID != clientID {
		return "", "", op.ErrInvalidRefreshToken
	}
	return PairwiseSubject(s.config.SubjectPepper, record.ClientID, record.AccountID), record.ID, nil
}

func (s *storageAdapter) SigningKey(_ context.Context) (op.SigningKey, error) {
	return signingKeyAdapter{id: s.config.SigningKeyID, key: s.config.SigningKey}, nil
}

func (s *storageAdapter) SignatureAlgorithms(_ context.Context) ([]jose.SignatureAlgorithm, error) {
	return []jose.SignatureAlgorithm{jose.EdDSA}, nil
}

func (s *storageAdapter) KeySet(_ context.Context) ([]op.Key, error) {
	return []op.Key{
		publicKeyAdapter{
			id:  s.config.SigningKeyID,
			key: s.config.SigningKey.Public().(ed25519.PublicKey),
		},
	}, nil
}

func (s *storageAdapter) GetClientByClientID(ctx context.Context, clientID string) (op.Client, error) {
	client, ok := s.clients[clientID]
	if !ok {
		return nil, ErrUnknownClient
	}
	return clientAdapter{
		cfg:          client,
		loginBaseURL: s.config.LoginBaseURL,
		callbackURL:  s.config.Issuer + PathCallback,
		devMode:      s.config.AllowInsecureLoopback,
		signedIn:     signedInBrowserFor(ctx, client.ID),
	}, nil
}

func (s *storageAdapter) AuthorizeClientIDSecret(_ context.Context, clientID, clientSecret string) error {
	client, ok := s.clients[clientID]
	if !ok || len(client.SecretHash) == 0 || clientSecret == "" {
		return ErrUnknownClient
	}
	candidate := HashSecret(clientSecret)
	if subtle.ConstantTimeCompare(candidate, client.SecretHash) != 1 {
		return ErrUnknownClient
	}
	return nil
}

func (s *storageAdapter) SetUserinfoFromScopes(_ context.Context, _ *oidc.UserInfo, _ string, _ string, _ []string) error {
	return nil
}

func (s *storageAdapter) SetUserinfoFromRequest(ctx context.Context, userinfo *oidc.UserInfo, request op.IDTokenRequest, scopes []string) error {
	accountID, ok := accountIDFromRequest(request)
	if !ok {
		return ErrInvalidToken
	}
	snapshot, err := s.config.Backend.LookupAccountSnapshot(ctx, accountID, s.config.Now())
	if err != nil {
		return err
	}
	userinfo.Subject = request.GetSubject()
	if hasScope(scopes, ScopeEmail) && snapshot.Email != "" && snapshot.EmailVerified {
		userinfo.Email = snapshot.Email
		userinfo.EmailVerified = oidc.Bool(true)
	}
	if hasScope(scopes, ScopeProfile) {
		userinfo.PreferredUsername = snapshot.Username
	}
	return nil
}

func (s *storageAdapter) SetUserinfoFromToken(ctx context.Context, userinfo *oidc.UserInfo, tokenID, subject, _ string) error {
	token, snapshot, err := s.config.Backend.LookupActiveAccessToken(ctx, tokenID, s.config.Now())
	if err != nil {
		return oidc.ErrInvalidRequest().WithDescription("access token is invalid or revoked")
	}
	expectedSub := PairwiseSubject(s.config.SubjectPepper, token.ClientID, snapshot.ID)
	if subject != expectedSub {
		return oidc.ErrInvalidRequest().WithDescription("access token is invalid or revoked")
	}
	userinfo.Subject = expectedSub
	if hasScope(token.Scopes, ScopeEmail) && snapshot.Email != "" && snapshot.EmailVerified {
		userinfo.Email = snapshot.Email
		userinfo.EmailVerified = oidc.Bool(true)
	}
	if hasScope(token.Scopes, ScopeProfile) {
		userinfo.PreferredUsername = snapshot.Username
	}
	if hasScope(token.Scopes, ScopeProducts) {
		userinfo.AppendClaims("entitlements", snapshot.ActiveProducts)
	}
	return nil
}

func (s *storageAdapter) SetIntrospectionFromToken(ctx context.Context, response *oidc.IntrospectionResponse, tokenID, subject, clientID string) error {
	token, snapshot, err := s.config.Backend.LookupActiveAccessToken(ctx, tokenID, s.config.Now())
	if err != nil {
		return ErrInvalidToken
	}
	if token.ClientID != clientID {
		return ErrInvalidToken
	}
	expectedSub := PairwiseSubject(s.config.SubjectPepper, token.ClientID, snapshot.ID)
	if subject != expectedSub {
		return ErrInvalidToken
	}
	response.Subject = expectedSub
	response.ClientID = token.ClientID
	response.Audience = oidc.Audience{token.ClientID}
	response.Scope = oidc.SpaceDelimitedArray(token.Scopes)
	response.Expiration = oidc.FromTime(token.ExpiresAt)
	if hasScope(token.Scopes, ScopeEmail) && snapshot.Email != "" && snapshot.EmailVerified {
		response.Email = snapshot.Email
		response.EmailVerified = oidc.Bool(true)
	}
	if hasScope(token.Scopes, ScopeProfile) {
		response.PreferredUsername = snapshot.Username
	}
	if hasScope(token.Scopes, ScopeProducts) {
		response.Claims = map[string]any{"entitlements": snapshot.ActiveProducts}
	}
	return nil
}

func (s *storageAdapter) GetPrivateClaimsFromScopes(_ context.Context, _ string, _ string, _ []string) (map[string]any, error) {
	return nil, nil
}

func (s *storageAdapter) GetPrivateClaimsFromRequest(ctx context.Context, request op.TokenRequest, scopes []string) (map[string]any, error) {
	if !hasScope(scopes, ScopeProducts) {
		return nil, nil
	}
	accountID, ok := accountIDFromRequest(request)
	if !ok {
		return nil, ErrInvalidToken
	}
	snapshot, err := s.config.Backend.LookupAccountSnapshot(ctx, accountID, s.config.Now())
	if err != nil {
		return nil, err
	}
	return map[string]any{"entitlements": snapshot.ActiveProducts}, nil
}

func (s *storageAdapter) GetKeyByIDAndClientID(_ context.Context, _ string, _ string) (*jose.JSONWebKey, error) {
	return nil, ErrUnknownClient
}

func (s *storageAdapter) ValidateJWTProfileScopes(_ context.Context, _ string, _ []string) ([]string, error) {
	return nil, ErrUnknownClient
}

func (s *storageAdapter) wrapAuthRequest(record AuthRequestRecord) *authRequestAdapter {
	sub := ""
	if record.AccountID != "" {
		sub = PairwiseSubject(s.config.SubjectPepper, record.ClientID, record.AccountID)
	}
	return &authRequestAdapter{record: record, subject: sub}
}

func accountIDFromRequest(request any) (string, bool) {
	switch req := request.(type) {
	case *authRequestAdapter:
		return req.record.AccountID, req.record.AccountID != ""
	case *refreshTokenRequestAdapter:
		return req.record.AccountID, req.record.AccountID != ""
	default:
		return "", false
	}
}

func randomID(byteLen int) (string, error) {
	buf := make([]byte, byteLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
