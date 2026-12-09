package thesvcs

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/modules"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

type oidcDiscovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
	fetchedAt             time.Time
}

type oidcJWKSet struct {
	keys      map[string]any // kid -> *rsa.PublicKey or *ecdsa.PublicKey
	fetchedAt time.Time
}

type oidcTxnCookie struct {
	State       string `json:"s"`
	Nonce       string `json:"n"`
	Verifier    string `json:"v"`
	RedirectURI string `json:"r"`
}

const (
	oidcCacheTTL      = 10 * time.Minute
	oidcTxnCookieName = "oidc_txn"
)

var (
	oidcHTTPClient = &http.Client{Timeout: 15 * time.Second}
	oidcCacheMu    sync.RWMutex
	oidcDiscCache  = make(map[string]*oidcDiscovery)
	oidcJWKSCache  = make(map[string]*oidcJWKSet)
)

func randomBase64URL(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func pkceS256Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func rewriteURLHost(rawURL, fromBase, toBase string) string {
	fromBase = strings.TrimRight(strings.TrimSpace(fromBase), "/")
	toBase = strings.TrimRight(strings.TrimSpace(toBase), "/")
	if fromBase == "" || toBase == "" || fromBase == toBase {
		return rawURL
	}
	uRaw, err1 := url.Parse(rawURL)
	uFrom, err2 := url.Parse(fromBase)
	uTo, err3 := url.Parse(toBase)
	if err1 != nil || err2 != nil || err3 != nil {
		return rawURL
	}
	if strings.EqualFold(uRaw.Host, uFrom.Host) {
		uRaw.Scheme = uTo.Scheme
		uRaw.Host = uTo.Host
		return uRaw.String()
	}
	return rawURL
}

func fetchOIDCDiscovery(ctx context.Context, cfg *core.OIDCConfig) (*oidcDiscovery, error) {
	backchannel := cfg.ResolveBackchannelIssuer()
	if backchannel == "" {
		return nil, fmt.Errorf("OIDC issuer_url is empty")
	}

	oidcCacheMu.RLock()
	cached := oidcDiscCache[backchannel]
	oidcCacheMu.RUnlock()
	if cached != nil && time.Since(cached.fetchedAt) < oidcCacheTTL {
		return cached, nil
	}

	discURL := backchannel + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := oidcHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("OIDC discovery failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("OIDC discovery returned HTTP %d", resp.StatusCode)
	}
	var doc oidcDiscovery
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return nil, fmt.Errorf("invalid OIDC discovery JSON: %w", err)
	}
	doc.fetchedAt = time.Now()

	oidcCacheMu.Lock()
	oidcDiscCache[backchannel] = &doc
	oidcCacheMu.Unlock()
	return &doc, nil
}

func fetchOIDCJWKS(ctx context.Context, jwksURL string, forceRefresh bool) (*oidcJWKSet, error) {
	if !forceRefresh {
		oidcCacheMu.RLock()
		cached := oidcJWKSCache[jwksURL]
		oidcCacheMu.RUnlock()
		if cached != nil && time.Since(cached.fetchedAt) < oidcCacheTTL {
			return cached, nil
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := oidcHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("JWKS fetch failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("JWKS endpoint returned HTTP %d", resp.StatusCode)
	}

	var raw struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
			Crv string `json:"crv"`
			X   string `json:"x"`
			Y   string `json:"y"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&raw); err != nil {
		return nil, fmt.Errorf("invalid JWKS JSON: %w", err)
	}

	keys := make(map[string]any, len(raw.Keys))
	for _, k := range raw.Keys {
		switch k.Kty {
		case "RSA":
			nBytes, err1 := base64.RawURLEncoding.DecodeString(k.N)
			eBytes, err2 := base64.RawURLEncoding.DecodeString(k.E)
			if err1 == nil && err2 == nil && len(nBytes) > 0 && len(eBytes) > 0 {
				var e int
				for _, b := range eBytes {
					e = e<<8 | int(b)
				}
				keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: e}
			}
		case "EC":
			xBytes, err1 := base64.RawURLEncoding.DecodeString(k.X)
			yBytes, err2 := base64.RawURLEncoding.DecodeString(k.Y)
			var curve elliptic.Curve
			switch k.Crv {
			case "P-256":
				curve = elliptic.P256()
			case "P-384":
				curve = elliptic.P384()
			case "P-521":
				curve = elliptic.P521()
			}
			if curve != nil && err1 == nil && err2 == nil {
				keys[k.Kid] = &ecdsa.PublicKey{
					Curve: curve,
					X:     new(big.Int).SetBytes(xBytes),
					Y:     new(big.Int).SetBytes(yBytes),
				}
			}
		}
	}

	set := &oidcJWKSet{keys: keys, fetchedAt: time.Now()}
	oidcCacheMu.Lock()
	oidcJWKSCache[jwksURL] = set
	oidcCacheMu.Unlock()
	return set, nil
}

func verifyOIDCIDToken(ctx context.Context, rawToken string, cfg *core.OIDCConfig, disc *oidcDiscovery, expectedNonce string) (jwt.MapClaims, error) {
	jwksURL := rewriteURLHost(disc.JWKSURI, cfg.IssuerURL, cfg.ResolveBackchannelIssuer())
	keyFunc := func(forceRefresh bool) jwt.Keyfunc {
		return func(token *jwt.Token) (any, error) {
			kid, _ := token.Header["kid"].(string)
			jwks, err := fetchOIDCJWKS(ctx, jwksURL, forceRefresh)
			if err != nil {
				return nil, err
			}
			if key, ok := jwks.keys[kid]; ok {
				return key, nil
			}
			if len(jwks.keys) == 1 && kid == "" {
				for _, k := range jwks.keys {
					return k, nil
				}
			}
			return nil, fmt.Errorf("JWKS key %q not found", kid)
		}
	}

	validMethods := []string{"RS256", "RS384", "RS512", "ES256", "ES384", "ES512"}
	claims := jwt.MapClaims{}
	tkn, err := jwt.ParseWithClaims(rawToken, claims, keyFunc(false), jwt.WithValidMethods(validMethods), jwt.WithAudience(cfg.ClientID))
	if err != nil {
		claims = jwt.MapClaims{}
		tkn, err = jwt.ParseWithClaims(rawToken, claims, keyFunc(true), jwt.WithValidMethods(validMethods), jwt.WithAudience(cfg.ClientID))
	}
	if err != nil || tkn == nil || !tkn.Valid {
		return nil, fmt.Errorf("id_token verification failed: %w", err)
	}

	iss, _ := claims.GetIssuer()
	pubIss := strings.TrimRight(strings.TrimSpace(cfg.IssuerURL), "/")
	backIss := cfg.ResolveBackchannelIssuer()
	if strings.TrimRight(iss, "/") != pubIss && strings.TrimRight(iss, "/") != backIss && strings.TrimRight(iss, "/") != strings.TrimRight(disc.Issuer, "/") {
		return nil, fmt.Errorf("unexpected id_token issuer %q", iss)
	}
	if expectedNonce != "" {
		if nonce, _ := claims["nonce"].(string); nonce != expectedNonce {
			return nil, fmt.Errorf("id_token nonce mismatch")
		}
	}
	return claims, nil
}

func sanitizeHostHeader(raw string) string {
	h := strings.TrimSpace(raw)
	if idx := strings.Index(h, ","); idx >= 0 {
		h = strings.TrimSpace(h[:idx])
	}
	if h == "" || strings.ContainsAny(h, " \t\r\n/\\@?#") {
		return ""
	}
	parsed, err := url.Parse("http://" + h)
	if err != nil || parsed.Host != h || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" {
		return ""
	}
	if host, port, err := net.SplitHostPort(h); err == nil {
		p, perr := strconv.Atoi(port)
		if host == "" || perr != nil || p < 1 || p > 65535 {
			return ""
		}
	}
	return h
}

func extractHostname(hostPort string) string {
	if h, _, err := net.SplitHostPort(hostPort); err == nil {
		return strings.ToLower(strings.Trim(h, "[]"))
	}
	return strings.ToLower(strings.Trim(hostPort, "[]"))
}

func signOIDCTxn(cfg core.TenantConfig, txn oidcTxnCookie) (string, error) {
	key := common.GetJWTKey(cfg)
	if len(key) == 0 {
		return "", fmt.Errorf("missing signing key")
	}
	raw, err := json.Marshal(txn)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + sig, nil
}

func verifyOIDCTxn(cfg core.TenantConfig, cookieVal string) (*oidcTxnCookie, error) {
	key := common.GetJWTKey(cfg)
	if len(key) == 0 {
		return nil, fmt.Errorf("missing signing key")
	}
	parts := strings.Split(cookieVal, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, fmt.Errorf("malformed transaction cookie")
	}
	gotSig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("invalid transaction signature encoding")
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(parts[0]))
	if !hmac.Equal(gotSig, mac.Sum(nil)) {
		return nil, fmt.Errorf("invalid transaction signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("invalid transaction payload encoding")
	}
	var txn oidcTxnCookie
	if err := json.Unmarshal(raw, &txn); err != nil {
		return nil, err
	}
	return &txn, nil
}

func resolveOIDCRedirectURI(c *gin.Context, cfg *core.OIDCConfig, mnemonic string) string {
	if cfg != nil && strings.TrimSpace(cfg.RedirectURL) != "" {
		return strings.TrimSpace(cfg.RedirectURL)
	}
	scheme := "http"
	if isSecureRequest(c) {
		scheme = "https"
	}
	reqHost := sanitizeHostHeader(c.Request.Host)
	fwdHost := sanitizeHostHeader(c.GetHeader("X-Forwarded-Host"))
	host := reqHost
	if fwdHost != "" {
		// Accept X-Forwarded-Host only when it is syntactically valid and matches the
		// request hostname (or when Request.Host is empty), preventing host-header poisoning.
		if reqHost == "" || strings.EqualFold(extractHostname(fwdHost), extractHostname(reqHost)) {
			host = fwdHost
		}
	}
	return fmt.Sprintf("%s://%s/api/%s/auth/oidc/callback", scheme, host, url.PathEscape(mnemonic))
}

func redirectSSOError(c *gin.Context, mnemonic, msg string) {
	target := fmt.Sprintf("/%s/theapp/?sso_error=%s", url.PathEscape(mnemonic), url.QueryEscape(msg))
	c.Redirect(http.StatusFound, target)
}

func handleAuthConfig(c *gin.Context) {
	cfg, ok := core.GetTenantConfig(c.Request.Context())
	if !ok {
		c.JSON(http.StatusNotFound, asErrorH("Tenant configuration not found"))
		return
	}
	authMode := cfg.GetAuthMode()
	ssoLabel := "Sign in with SSO"
	if cfg.OIDC != nil && strings.TrimSpace(cfg.OIDC.Label) != "" {
		ssoLabel = strings.TrimSpace(cfg.OIDC.Label)
	}
	c.JSON(http.StatusOK, gin.H{
		"authMode": authMode,
		"ssoLabel": ssoLabel,
	})
}

func handleOIDCLogin(c *gin.Context) {
	mnemonic := c.Param(core.MNEMONIC)
	cfg, ok := core.GetTenantConfig(c.Request.Context())
	if !ok || cfg.GetAuthMode() == core.AUTH_MODE_LOCAL || cfg.OIDC == nil {
		redirectSSOError(c, mnemonic, "SSO is not configured for this tenant.")
		return
	}

	disc, err := fetchOIDCDiscovery(c.Request.Context(), cfg.OIDC)
	if err != nil {
		redirectSSOError(c, mnemonic, "Unable to reach SSO identity provider.")
		return
	}

	state, err1 := randomBase64URL(24)
	nonce, err2 := randomBase64URL(24)
	verifier, err3 := randomBase64URL(32)
	if err1 != nil || err2 != nil || err3 != nil {
		redirectSSOError(c, mnemonic, "Failed to initialize SSO transaction.")
		return
	}
	redirectURI := resolveOIDCRedirectURI(c, cfg.OIDC, mnemonic)
	txnVal, signErr := signOIDCTxn(cfg, oidcTxnCookie{
		State:       state,
		Nonce:       nonce,
		Verifier:    verifier,
		RedirectURI: redirectURI,
	})
	if signErr != nil {
		redirectSSOError(c, mnemonic, "Failed to sign SSO transaction.")
		return
	}
	setScopedCookie(c, oidcTxnCookieName, txnVal, 300, "/api/"+mnemonic+"/auth")

	scopes := cfg.OIDC.Scopes
	if len(scopes) == 0 {
		scopes = []string{"openid", "profile", "email"}
	}
	authEndpoint := rewriteURLHost(disc.AuthorizationEndpoint, cfg.OIDC.ResolveBackchannelIssuer(), cfg.OIDC.IssuerURL)
	u, err := url.Parse(authEndpoint)
	if err != nil {
		redirectSSOError(c, mnemonic, "Invalid SSO authorization endpoint.")
		return
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", cfg.OIDC.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", strings.Join(scopes, " "))
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", pkceS256Challenge(verifier))
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()

	c.Redirect(http.StatusFound, u.String())
}

func handleOIDCCallback(c *gin.Context) {
	mnemonic := c.Param(core.MNEMONIC)
	cfg, ok := core.GetTenantConfig(c.Request.Context())
	if !ok || cfg.GetAuthMode() == core.AUTH_MODE_LOCAL || cfg.OIDC == nil {
		redirectSSOError(c, mnemonic, "SSO is not configured for this tenant.")
		return
	}

	// Always clear transaction cookie
	defer setScopedCookie(c, oidcTxnCookieName, "", -1, "/api/"+mnemonic+"/auth")

	if idpErr := c.Query("error"); idpErr != "" {
		desc := c.Query("error_description")
		if desc == "" {
			desc = idpErr
		}
		redirectSSOError(c, mnemonic, "SSO login failed: "+desc)
		return
	}

	rawTxn, err := c.Cookie(oidcTxnCookieName)
	if err != nil || rawTxn == "" {
		redirectSSOError(c, mnemonic, "SSO login session expired. Please try again.")
		return
	}
	txn, err := verifyOIDCTxn(cfg, rawTxn)
	if err != nil || txn == nil || txn.State == "" || txn.State != c.Query("state") {
		redirectSSOError(c, mnemonic, "SSO state validation failed.")
		return
	}

	code := strings.TrimSpace(c.Query("code"))
	if code == "" {
		redirectSSOError(c, mnemonic, "Missing authorization code from SSO provider.")
		return
	}

	disc, err := fetchOIDCDiscovery(c.Request.Context(), cfg.OIDC)
	if err != nil {
		redirectSSOError(c, mnemonic, "Unable to reach SSO identity provider.")
		return
	}

	tokenEndpoint := rewriteURLHost(disc.TokenEndpoint, cfg.OIDC.IssuerURL, cfg.OIDC.ResolveBackchannelIssuer())
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {txn.RedirectURI},
		"client_id":     {cfg.OIDC.ClientID},
		"code_verifier": {txn.Verifier},
	}
	if secret := cfg.OIDC.ResolveClientSecret(); secret != "" {
		form.Set("client_secret", secret)
	}

	tokenReq, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		redirectSSOError(c, mnemonic, "Failed to create token exchange request.")
		return
	}
	tokenReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokenReq.Header.Set("Accept", "application/json")

	tokenResp, err := oidcHTTPClient.Do(tokenReq)
	if err != nil {
		redirectSSOError(c, mnemonic, "SSO token exchange failed.")
		return
	}
	defer tokenResp.Body.Close()
	if tokenResp.StatusCode != http.StatusOK {
		redirectSSOError(c, mnemonic, fmt.Sprintf("SSO token exchange rejected (HTTP %d).", tokenResp.StatusCode))
		return
	}

	var tokenPayload struct {
		IDToken string `json:"id_token"`
	}
	if err := json.NewDecoder(io.LimitReader(tokenResp.Body, 1<<20)).Decode(&tokenPayload); err != nil || tokenPayload.IDToken == "" {
		redirectSSOError(c, mnemonic, "SSO provider did not return an id_token.")
		return
	}

	idClaims, err := verifyOIDCIDToken(c.Request.Context(), tokenPayload.IDToken, cfg.OIDC, disc, txn.Nonce)
	if err != nil {
		redirectSSOError(c, mnemonic, "Invalid SSO identity token.")
		return
	}

	claimKey := strings.TrimSpace(cfg.OIDC.UserIDClaim)
	if claimKey == "" {
		claimKey = "preferred_username"
	}
	candidateUID := strings.TrimSpace(core.Extract[string](idClaims[claimKey]))
	email := strings.TrimSpace(core.Extract[string](idClaims["email"]))
	if candidateUID == "" {
		candidateUID = strings.TrimSpace(core.Extract[string](idClaims["sub"]))
	}

	user, cerr := modules.ResolveSSOUser(c.Request.Context(), mnemonic, candidateUID, email)
	if cerr != nil {
		redirectSSOError(c, mnemonic, fmt.Sprintf("SSO user %q is not authorized for tenant %s.", candidateUID, mnemonic))
		return
	}
	if core.IsTenantAdminUser(user.UserID, mnemonic) {
		redirectSSOError(c, mnemonic, "Tenant administrator cannot sign in via SSO; use /:mnemonic/theadmin/.")
		return
	}

	loginSessionID := fmt.Sprintf("%s_%d", strings.TrimSpace(user.UserID), time.Now().UTC().UnixNano())
	token, terr := common.GenerateTokenWithProvider(c.Request.Context(), user.UserID, user.Username, sessionTTL, loginSessionID, core.AUTH_MODE_OIDC)
	if terr != nil {
		redirectSSOError(c, mnemonic, "Failed to issue session token.")
		return
	}

	setScopedCookie(c, authCookieName, token, sessionTTLSeconds, "/api/"+mnemonic)
	c.Redirect(http.StatusFound, fmt.Sprintf("/%s/theapp/", url.PathEscape(mnemonic)))
}

func handleAuthSession(c *gin.Context) {
	renewSessionIfEligible(c)
	claimsVal, exists := c.Get(ginKeyClaims)
	claims, ok := claimsVal.(*common.Claims)
	if !exists || !ok || claims == nil {
		c.Status(http.StatusUnauthorized)
		return
	}
	mnemonic := c.Param(core.MNEMONIC)
	user, cerr := modules.ResolveSSOUser(c.Request.Context(), mnemonic, claims.UserId, "")
	if cerr != nil {
		c.Status(http.StatusUnauthorized)
		return
	}
	if claims.AuthProvider != "" {
		user.AuthProvider = claims.AuthProvider
	} else {
		user.AuthProvider = core.AUTH_MODE_LOCAL
	}

	ttl := sessionTTLSeconds
	if claims.ExpiresAt != nil {
		if rem := int(time.Until(claims.ExpiresAt.Time).Seconds()); rem > 0 {
			ttl = rem
		}
	}
	c.Header(headerSessionTTL, fmt.Sprintf("%d", ttl))
	c.Header(headerExposeHeaders, headerSessionTTL)

	tenantModules, moduleLongRunningPaths := collectTenantModulesAndLRPaths(c)
	c.JSON(http.StatusOK, gin.H{
		"user":             user,
		"loginSessionId":   claims.SessionId,
		"modules":          tenantModules,
		"longRunningPaths": moduleLongRunningPaths,
		"ttl":              ttl,
		"routes": gin.H{
			"service":            "/api/:mnemonic/s/:module",
			"longRunningService": "/api/:mnemonic/lr/s/:module",
			"info":               "/api/:mnemonic/i/:module",
		},
	})
}

func handleAuthLogout(c *gin.Context) {
	mnemonic := c.Param(core.MNEMONIC)
	clearAuthCookie(c, mnemonic)
	setScopedCookie(c, oidcTxnCookieName, "", -1, "/api/"+mnemonic+"/auth")
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
