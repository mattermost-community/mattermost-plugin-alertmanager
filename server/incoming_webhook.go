package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/idna"

	"github.com/mattermost/mattermost/server/public/model"
)

// redactHookID returns a short, non-reversible fingerprint of a webhook ID for
// log correlation (CL-13). A webhook ID is a durable bearer token — anyone
// holding it can POST to /hooks/<id> unauthenticated — so the raw value must
// never reach the logs, which flow to centralized aggregators readable far more
// widely than the bound channel. The SHA-256 prefix is stable enough to
// correlate log lines about the same webhook without disclosing the token.
func redactHookID(id string) string {
	if id == "" {
		return "(none)"
	}
	sum := sha256.Sum256([]byte(id))
	return "sha256:" + hex.EncodeToString(sum[:4])
}

// This file owns the "plugin programmatically creates Mattermost incoming
// webhooks" subsystem. The plugin RPC API doesn't expose IncomingWebhook
// CRUD; we route through Client4 (the admin HTTP API).
//
// Authentication strategy: at slash-command time, the plugin mints an
// *ephemeral* personal access token for the calling sysadmin (who already
// has all the permissions we need), makes the Client4 calls, then revokes
// the PAT. The webhook ends up with user_id = calling admin, but its
// posts are rendered as @alertmanagerbot via the Username/IconURL
// override fields. So:
//
//   - The webhook keeps working after the admin is deactivated.
//     Mattermost's incoming webhook handler authenticates by hook-id,
//     not by owner-active-status.
//   - Posts always look like the bot regardless of who created the
//     webhook. (Requires System Console → Integrations → Integration
//     Management → "Enable Integrations to override usernames" and
//     "...icons" → true.)
//   - The PAT is short-lived (typically <100ms), revoked before the
//     slash command returns.
//
// Why not mint a PAT for the bot user: bots default to roles without
// manage_incoming_webhooks permission, and the plugin API doesn't expose
// UpdateRole / GetRoleByName to fix that. The calling sysadmin's PAT
// inherits their permissions, so it just works.

const (
	ephemeralTokenDescription = "Ephemeral token for the Alertmanager plugin's webhook management. Revoked immediately after use; safe to ignore if seen in audit logs."

	// webhookUsername and webhookIconURL are baked into every webhook
	// the plugin creates. Mattermost's webhook handler honors these as
	// overrides on each post, so output looks like @alertmanagerbot
	// even though the webhook's user_id is the calling admin.
	webhookUsername = "alertmanagerbot"
	webhookIconURL  = "/plugins/com.mattermost.alertmanager/public/alertmanager-logo.png"
)

// ephemeralClient4 mints a short-lived PAT for the given user, returns
// an authenticated Client4 plus a cleanup func that revokes the token.
// Callers must always defer cleanup() right after a successful call.
//
// The Client4 points at the local Mattermost process (localhost +
// ListenAddress) rather than SiteURL. The plugin runs inside the MM
// server process; routing its own API calls back through the public
// Ingress (which SiteURL points at in K8s) would be a network u-turn
// out through the cluster egress and back through the LB. Localhost
// is the same MM pod, no detour.
func (p *Plugin) ephemeralClient4(userID string) (*model.Client4, func(), error) {
	tok, appErr := p.API.CreateUserAccessToken(&model.UserAccessToken{
		UserId:      userID,
		Description: ephemeralTokenDescription,
	})
	if appErr != nil {
		return nil, nil, fmt.Errorf("mint ephemeral PAT for user %s: %w", userID, appErr)
	}

	cleanup := func() {
		if appErr := p.API.RevokeUserAccessToken(tok.Id); appErr != nil {
			p.API.LogWarn("failed to revoke ephemeral PAT (will linger until manually cleaned)",
				"tokenID", tok.Id, "err", appErr.Error())
		}
	}

	c := model.NewAPIv4Client(p.localBaseURL())
	c.SetToken(tok.Token)
	// NewAPIv4Client hands back a zero-value http.Client (Timeout 0 = wait
	// forever). These are loopback self-calls, so give them a real ceiling
	// (CL-25): a single hung call must not stall the reconciler — which probes
	// serially and, before CL-25's lock-scope narrowing, held the config write
	// lock while doing so — and wedge every lifecycle command with no recovery
	// short of a plugin restart.
	c.HTTPClient = &http.Client{Timeout: ephemeralClientTimeout}
	return c, cleanup, nil
}

// ephemeralClientTimeout bounds each self-directed Client4 call the reconciler
// makes over loopback. Generous for a local call, short enough that a wedged
// Mattermost can't hang the reconciler indefinitely.
const ephemeralClientTimeout = 10 * time.Second

// localBaseURL returns the URL the plugin should use to reach its own
// Mattermost process via Client4. Reads ServiceSettings.ListenAddress
// to compose http://localhost<addr>. Falls back to :8065 if not set
// (Mattermost's documented default).
//
// Why not SiteURL: in K8s deployments SiteURL is the public Ingress
// URL — routing plugin → MM-self calls through Ingress means
// pod → egress → LB → Ingress → pod, which is wasteful and breaks
// under restrictive NetworkPolicy. Localhost is always reachable
// because the plugin is in-process with MM.
func (p *Plugin) localBaseURL() string {
	listenAddr := ":8065"
	if cfg := p.API.GetConfig(); cfg != nil && cfg.ServiceSettings.ListenAddress != nil {
		if la := strings.TrimSpace(*cfg.ServiceSettings.ListenAddress); la != "" {
			listenAddr = la
		}
	}
	// ListenAddress is typically ":8065" or "0.0.0.0:8065" — strip a
	// leading wildcard host so we hit localhost specifically.
	if idx := strings.Index(listenAddr, ":"); idx > 0 {
		listenAddr = listenAddr[idx:]
	}
	return "http://localhost" + listenAddr
}

// incomingWebhookDisplayNameMax mirrors Mattermost server's
// model.IncomingWebhookDisplayNameMaxLength constant (64). Importing
// that constant directly would pull in the server module's heavy
// dependencies; mirroring it here keeps the plugin's import surface
// small. If MM ever changes the limit, this value drifts and we'd
// see "Invalid title" errors on previously-fitting names — the
// failure mode is loud, not silent.
const incomingWebhookDisplayNameMax = 64

// webhookRollbackWarning is the admin-facing note appended when a rollback's
// webhook deletion FAILS, so a live orphan bearer token isn't left silently with
// the response still claiming "rolled back". It identifies the orphan by display
// name (System Console → Integrations → Incoming Webhooks) rather than printing
// the raw hook ID, which is itself a bearer credential we must not leak (CL-13).
func webhookRollbackWarning(displayName string) string {
	return fmt.Sprintf("\n\n:warning: Couldn't delete the webhook created for this operation — a live orphan may remain. Remove it manually in **System Console → Integrations → Incoming Webhooks** (look for `%s`).", displayName)
}

// truncateMiddle shortens s to at most max bytes by eliding the MIDDLE and
// inserting "...", preserving both ends. Webhook display names are
// <base>--<team>-<channel>; the base at the head and the channel at the tail are
// the disambiguating parts, so a plain tail-chop (which drops the channel) can
// make two long names collide visually. Inputs here are ASCII slugs, so byte
// slicing can't split a multi-byte rune.
func truncateMiddle(s string, max int) string {
	if len(s) <= max {
		return s
	}
	const ellipsis = "..."
	if max <= len(ellipsis) {
		return s[:max]
	}
	keep := max - len(ellipsis)
	head := (keep + 1) / 2 // bias the extra byte to the head
	tail := keep - head
	return s[:head] + ellipsis + s[len(s)-tail:]
}

// createIncomingWebhook registers a Mattermost incoming webhook in the
// destination channel. The hook is technically owned by the calling
// admin (since the PAT we minted is theirs), but Username/IconURL
// override fields ensure posts render as @alertmanagerbot.
//
// The displayName is truncated to the MM-server limit because long
// receiver-format names (<base>--<team>-<channel>, all three segments
// can be long slugs) can overflow the 64-char cap. Truncation keeps the
// create call from failing with "Invalid title"; the receiver's full
// identity is preserved in plugin config and the AM YAML, where the
// truncation doesn't apply. truncateMiddle keeps BOTH ends (the category/slug
// head and the channel tail), since those are what distinguish two webhooks in
// the System Console list — a plain tail-chop would drop the channel and make
// long names look identical. The display name is cosmetic (nothing keys on it;
// reconcile matches WebhookID), so a truncation collision would only be a
// display nuisance, never a misroute — but keeping both ends avoids even that.
//
// Returns the hook ID — that's the public identifier going into the URL
// path /hooks/<id>.
func (p *Plugin) createIncomingWebhook(callerUserID, channelID, displayName string) (string, error) {
	c, cleanup, err := p.ephemeralClient4(callerUserID)
	if err != nil {
		return "", err
	}
	defer cleanup()

	displayName = truncateMiddle(displayName, incomingWebhookDisplayNameMax)

	hook := &model.IncomingWebhook{
		ChannelId:   channelID,
		UserId:      callerUserID,
		DisplayName: displayName,
		Description: "Managed by the Mattermost Alertmanager plugin. Do not edit manually.",
		Username:    webhookUsername,
		IconURL:     webhookIconURL,
	}
	created, _, err := c.CreateIncomingWebhook(context.Background(), hook)
	if err != nil {
		return "", fmt.Errorf("create incoming webhook: %w", err)
	}
	return created.Id, nil
}

// deleteIncomingWebhook revokes a webhook by ID. Sysadmin role grants
// manage_others_incoming_webhooks so we can delete webhooks regardless
// of original owner. Tolerant of "already gone."
func (p *Plugin) deleteIncomingWebhook(callerUserID, hookID string) error {
	c, cleanup, err := p.ephemeralClient4(callerUserID)
	if err != nil {
		return err
	}
	defer cleanup()

	resp, err := c.DeleteIncomingWebhook(context.Background(), hookID)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return nil
		}
		return webhookDeleteError(hookID, err)
	}
	return nil
}

// scrubHookID replaces every raw occurrence of hookID in s with its redaction.
// Client4 transport errors embed the failed request URL — for webhook ops that
// path is /api/v4/hooks/incoming/<id>, so the raw hook ID (a durable bearer
// token) can ride into logs/errors through err.Error() even when the dedicated
// log field is redacted (CL-13). The static redaction guard can't see that
// runtime value, so scrub it at the boundary. No-op for an empty ID.
func scrubHookID(s, hookID string) string {
	if hookID == "" {
		return s
	}
	return strings.ReplaceAll(s, hookID, redactHookID(hookID))
}

// redactedError carries a log-safe, redacted message while preserving the
// original cause for errors.Is / errors.As / Unwrap. Used where the cause's text
// can embed a bearer credential (see scrubHookID) — %w alone would copy that text
// verbatim into Error().
type redactedError struct {
	msg   string
	cause error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.cause }

// webhookDeleteError wraps a webhook-delete failure WITHOUT the raw hook ID in
// the message OR the wrapped cause's text. The returned error flows to the logs
// via err.Error() at several call sites — a raw ID (in the message prefix OR in
// the Client4 transport error's request URL) would undo the redaction those
// sites apply to the dedicated log field (CL-13): a webhook ID is a durable
// bearer token and logs reach a wider audience than the bound channel. The
// original cause is preserved via Unwrap for errors.Is/As.
func webhookDeleteError(hookID string, err error) error {
	if err == nil {
		return nil // no failure, no error — and avoids err.Error() on a nil cause
	}
	return &redactedError{
		msg:   fmt.Sprintf("delete incoming webhook %s: %s", redactHookID(hookID), scrubHookID(err.Error(), hookID)),
		cause: err,
	}
}

// webhookURLForReceiver resolves the api_url with per-receiver
// precedence. Resolution order:
//
//  1. ac.WebhookHostOverride — set via /alertmanager config add webhook-host=...
//     for multi-cluster pattern C (each cluster has a different
//     network path to MM)
//  2. WebhookHost plugin setting — global default for the deployment
//  3. SiteURL — fallback for bare-metal where AM and MM share a host
//
// The resulting URL is what AM uses to POST alert notifications,
// NOT the URL the plugin uses for its own self-API calls (that's
// localBaseURL — always localhost) NOR the URL embedded in runbook
// links (that's runbookDefaultURL — always SiteURL).
func (p *Plugin) webhookURLForReceiver(ac alertConfig) string {
	host := ac.WebhookHostOverride
	if host == "" {
		host = p.getConfiguration().WebhookHost
	}
	if host == "" {
		host = p.siteURL()
	}
	return fmt.Sprintf("%s/hooks/%s", host, ac.WebhookID)
}

// runbookDefaultURL returns the plugin-hosted runbook page URL for a
// receiver slug — the URL the canonical template falls back to when
// the alert's `runbook_url` annotation isn't set.
//
// Points at the rendered .html file directly because Mattermost's
// plugin static file handler doesn't auto-resolve trailing slashes to
// index.html / home.html the way a normal web server does. Earlier
// "/<slug>/" pattern 404'd; "/<slug>.html" hits the real file.
//
// Always uses SiteURL, never WebhookHost. The runbook URL ends up in
// the chat post text and is clicked by users in their browsers — they
// reach MM through Ingress / public hostname, not the cluster-internal
// service.
func (p *Plugin) runbookDefaultURL(slug string) string {
	return fmt.Sprintf("%s/plugins/%s/public/runbooks/%s.html", p.siteURL(), Manifest.Id, slug)
}

// safeSiteURL is an ASCII allowlist: it leaves out the characters that break
// out of the markdown links, Alertmanager template text and quoted YAML the
// SiteURL is baked into (( ) { } < > ' " ` \, whitespace), and all non-ASCII,
// since YAML treats U+0085, U+2028 and U+2029 as line breaks. Mattermost's own
// SiteURL validation accepts all of these. [ ] stay for IPv6 hosts. ? and #
// are left out because every link appends /plugins/... to the SiteURL.
var safeSiteURL = regexp.MustCompile(`^https?://[A-Za-z0-9._~:/\[\]@!$&*+,;=%-]+$`)

const siteURLPlaceholder = "https://CHANGE-ME-mattermost-site-url"

// normalizeSiteURL turns an internationalized host into punycode and
// percent-encodes every path byte safeSiteURL would reject, so a valid SiteURL
// such as https://chat.bücher.de/o'brien still gets real links. ? and # are
// kept for safeSiteURL to reject, and so is a host that is not a valid domain.
func normalizeSiteURL(raw string) string {
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return raw
	}
	authority, tail := rest, ""
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		authority, tail = rest[:i], rest[i:]
	}
	u, err := url.Parse(scheme + "://" + authority)
	if err != nil || u.Hostname() == "" {
		return raw
	}
	host := u.Hostname()
	if net.ParseIP(host) == nil {
		if host, err = idna.Lookup.ToASCII(host); err != nil {
			return raw
		}
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port := u.Port(); port != "" {
		host += ":" + port
	}
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		host = authority[:at+1] + host
	}

	var b strings.Builder
	for i := 0; i < len(tail); i++ {
		c := tail[i]
		if c < 0x20 || c == 0x7f {
			return raw
		}
		if c == '?' || c == '#' || strings.IndexByte(siteURLPathBytes, c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return scheme + "://" + host + b.String()
}

// siteURLPathBytes are the path bytes safeSiteURL allows, minus [ ], which are
// only for IPv6 hosts.
const siteURLPathBytes = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._~:/@!$&*+,;=%-"

// siteURL returns the configured Mattermost SiteURL with trailing
// slash trimmed, or a clearly-bogus placeholder if SiteURL is unset or
// unsafe. The placeholder shows up in rendered YAML so an admin pasting
// an unconfigured system's output sees what's missing.
func (p *Plugin) siteURL() string {
	cfg := p.API.GetConfig()
	if cfg == nil || cfg.ServiceSettings.SiteURL == nil {
		return siteURLPlaceholder
	}
	trimmed := normalizeSiteURL(strings.TrimRight(*cfg.ServiceSettings.SiteURL, "/"))
	if trimmed == "" {
		return siteURLPlaceholder
	}
	if !safeSiteURL.MatchString(trimmed) {
		if prev := p.unsafeSiteURLWarned.Swap(trimmed); prev != trimmed {
			p.API.LogWarn("SiteURL contains characters that are unsafe in generated links and Alertmanager config; using a placeholder until it is fixed",
				"site_url", strconv.QuoteToASCII(trimmed))
		}
		return siteURLPlaceholder
	}
	return trimmed
}
