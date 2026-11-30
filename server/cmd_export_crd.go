package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"

	"github.com/mattermost/mattermost/server/public/model"
)

// CRD export path (`/alertmanager format export crd` and `config add ... crd`).
// Groups channel-scoped receivers by their shared webhook (the plugin's
// one-webhook-per-group model), and emits, per group, a Secret + an
// AlertmanagerConfig (v1alpha1). See docs/KUBERNETES.md.

// defaultCRDNamespace is where the generated Secret + AlertmanagerConfig land
// unless overridden with namespace=. kube-prometheus-stack's default.
const defaultCRDNamespace = "monitoring"

// Output formats accepted by the format words on add and export.
const (
	formatStandard = "standard" // flat alertmanager.yml
	formatCRD      = "crd"      // Prometheus Operator AlertmanagerConfig
)

// crdNamespaceRegex matches a valid Kubernetes namespace name: an RFC 1123 DNS
// label — lowercase alphanumerics and '-', starting and ending alphanumeric.
var crdNamespaceRegex = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// validateCRDNamespace rejects a user-supplied namespace= that isn't a valid
// Kubernetes namespace. The value comes straight from the slash-command args
// and flows into generated AlertmanagerConfig/Secret manifests
// (metadata.namespace), so an unvalidated value could yield broken or injected
// YAML. We reject rather than silently coerce (unlike sanitizeK8sName) so the
// operator isn't surprised by output landing in a different namespace.
func validateCRDNamespace(ns string) error {
	if len(ns) > 63 {
		return fmt.Errorf("namespace %q is too long (max 63 characters)", ns)
	}
	if !crdNamespaceRegex.MatchString(ns) {
		return fmt.Errorf("namespace %q is not a valid Kubernetes namespace (lowercase letters, digits and '-'; must start and end with a letter or digit)", ns)
	}
	return nil
}

// sanitizeK8sName lowercases and coerces s into an RFC1123-ish DNS label
// (a-z, 0-9, '-'), collapsing any other run to a single '-' and trimming
// leading/trailing '-'. Mattermost channel/team slugs are already close, so
// this is usually a no-op; it defends against the occasional stray character.
func sanitizeK8sName(s string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(s) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevDash = false
		default:
			if !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

// crdNameMaxLen is the Kubernetes cap on metadata.name (a DNS subdomain).
const crdNameMaxLen = 253

// crdNameReserve is the room left for the longest prefix + suffix a generated
// object name can carry ("mattermost-alertmanager-" + base + "-<n>" or
// "-mattermost-operator" + "-fallback", the longest pack suffix), so crdBaseName's budget guarantees the
// final decorated name fits crdNameMaxLen regardless of which of the three names
// uses it.
const crdNameReserve = 64

// crdBaseName builds the team-qualified base shared by every generated CRD object
// name (Secret, AlertmanagerConfig, fallback receiver). Channel names are unique
// only PER TEAM, so a channel-only base let two teams' `~alerts` exports produce
// byte-identical metadata.name values that kubectl apply would silently merge —
// one team's Secret/route overwriting the other's (CL-34). Qualifying with the
// team mirrors receiverNameForChannel's <team>-<channel> identity.
//
// When the sanitized <team>-<channel> would push a decorated name past the DNS
// cap, it is truncated with a stable hash of the FULL base rather than a plain
// cut, so two long pairs sharing a prefix don't collapse to the same name — the
// mapping stays injective (CL-35).
func crdBaseName(team, channel string) string {
	// Injectivity: the readable `<team>-<channel>` join alone is ambiguous —
	// team="a-b"/channel="c" and team="a"/channel="b-c" both sanitize to
	// "a-b-c", colliding two teams' Secret/AlertmanagerConfig names in one
	// namespace even for short names (the old truncation-only hash didn't help;
	// it hashed that already-ambiguous string). Always suffix a short hash of the
	// UNAMBIGUOUS tuple — NUL-joined, and NUL can't appear in a slug, so distinct
	// (team, channel) pairs always hash differently and never collide (CL-34/35).
	readable := sanitizeK8sName(team) + "-" + sanitizeK8sName(channel)
	sum := sha256.Sum256([]byte(team + "\x00" + channel))
	h := hex.EncodeToString(sum[:4]) // 8 hex chars
	base := readable + "-" + h
	budget := crdNameMaxLen - crdNameReserve
	if len(base) <= budget {
		return base
	}
	// Over budget: truncate the readable part but ALWAYS keep the hash — it
	// carries the injective identity that prevents the collision.
	keep := budget - len(h) - 1 // -1 for the joining '-'
	if keep < 1 {
		return h
	}
	return strings.TrimRight(readable[:keep], "-") + "-" + h
}

// assembleCRDManifest builds the full multi-document manifest (Secret +
// AlertmanagerConfig per shared-webhook group) for the given receivers, joined
// with `---`. Returns the manifest and the number of AlertmanagerConfigs.
func (p *Plugin) assembleCRDManifest(scoped []alertConfig, namespace string) (string, int) {
	// Preserve first-seen order so output is deterministic across runs.
	type group struct {
		url     string
		team    string
		channel string
		pack    string
		specs   []crdReceiverSpec
	}
	order := make([]string, 0)
	groups := make(map[string]*group)

	for _, ac := range scoped {
		url := p.webhookURLForReceiver(ac)
		// A pack gets its own AlertmanagerConfig: it gates the parent route on
		// alertname, which would hide any runbook receiver sharing the webhook.
		key := url + "|" + ac.Pack
		g := groups[key]
		if g == nil {
			g = &group{url: url, team: ac.Team, channel: ac.Channel, pack: ac.Pack}
			groups[key] = g
			order = append(order, key)
		}
		slug := receiverBaseSlug(ac.Name)
		g.specs = append(g.specs, crdReceiverSpec{
			slug:              slug,
			name:              ac.Name,
			channel:           ac.Channel,
			runbookDefaultURL: p.runbookDefaultURL(slug),
			iconURL:           p.siteURL() + webhookIconURL,
			kind:              ac.resolvedKind(),
			mmNamespace:       ac.MMNamespace,
		})
	}

	runbookGroups := 0
	for _, key := range order {
		if groups[key].pack == "" {
			runbookGroups++
		}
	}

	var out strings.Builder
	numbered := 0
	for i, key := range order {
		g := groups[key]
		// Suffix disambiguates when one channel has receivers across multiple
		// shared webhooks (multiple /alertmanager config add groups). Only
		// runbook groups are counted, so adding the operator alerts to a channel
		// never renames the runbook group's objects.
		suffix := ""
		if g.pack != "" {
			// The alert set always carries its own name, or it would produce the
			// same object names as the runbook group and overwrite it.
			suffix = "-" + g.pack
		} else {
			numbered++
			if runbookGroups > 1 {
				suffix = fmt.Sprintf("-%d", numbered)
			}
		}
		// Team-qualified base so two teams sharing a channel name can't produce
		// colliding object names in the same namespace (CL-34/CL-35).
		baseName := crdBaseName(g.team, g.channel)
		secretName := "alertmanager-webhook-" + baseName + suffix
		fallbackName := baseName + suffix + "-fallback"
		crName := "mattermost-alertmanager-" + baseName + suffix

		// Prepend the synthesized fallback receiver (the parent route's
		// catch-all), then the group's receivers — all sharing one Secret.
		specs := make([]crdReceiverSpec, 0, len(g.specs)+1)
		specs = append(specs, crdReceiverSpec{
			name:       fallbackName,
			secretName: secretName,
			channel:    g.channel,
			iconURL:    p.siteURL() + webhookIconURL,
		})
		for _, s := range g.specs {
			s.secretName = secretName
			specs = append(specs, s)
		}

		if i > 0 {
			out.WriteString("---\n")
		}
		out.WriteString(renderWebhookSecret(secretName, namespace, g.url))
		out.WriteString("---\n")
		out.WriteString(renderAlertmanagerConfig(crName, namespace, fallbackName, specs))
		out.WriteString("\n")
	}
	return out.String(), len(order)
}

// handleExportCRD is the `format export crd` path: assemble the
// AlertmanagerConfig + Secret manifest for the channel's receivers and DM it,
// with the PrometheusRule for the runbooks those receivers cover attached to
// the same message.
func (p *Plugin) handleExportCRD(args *model.CommandArgs, scoped []alertConfig, namespace string) (string, error) {
	manifest, crCount := p.assembleCRDManifest(scoped, namespace)
	rules, rulesReason := p.rulesFileForChannel(rulesContext{namespace: namespace, format: formatCRD, allowlist: true}, scoped)

	if err := p.dmCRDBundle(args.UserId, manifest, crCount, namespace, rules); err != nil {
		// DM failed — inline the manifest so the operator config isn't lost.
		return fmt.Sprintf(
			":warning: Couldn't DM the manifest (%v). Inline copy below — review and `kubectl apply -n %s`:\n\n```yaml\n%s```\n",
			err, namespace, manifest,
		), nil
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf(":page_facing_up: Exported %d receiver(s) as **%d AlertmanagerConfig(s)** (v1alpha1) to your DM with `@%s`.\n\n", len(scoped), crCount, webhookUsername))
	b.WriteString(fmt.Sprintf("Open the DM, review `alertmanager-config.yaml`, then `kubectl apply -n %s -f alertmanager-config.yaml`. The Secret carries the webhook URL and the file is auto-deleted after the configured TTL.\n\n", namespace))
	b.WriteString(fmt.Sprintf(":book: Details + operator gotchas: [Kubernetes guide](%s).\n", p.helpPageURL("KUBERNETES.md")))

	b.WriteString(rulesReply(rules, rulesReason, true))
	return b.String(), nil
}

// dmCRDBundle DMs the assembled CRD manifest as a single file, with kubectl
// apply guidance. Mirrors dmYAMLBundle's delivery + auto-delete tracking (the
// manifest embeds webhook URLs in the Secret, so it's TTL-cleaned too). A
// non-nil rules file rides in the same post.
func (p *Plugin) dmCRDBundle(userID, manifest string, crCount int, namespace string, rules *rulesFile) error {
	dm, appErr := p.API.GetDirectChannel(p.BotUserID, userID)
	if appErr != nil {
		return fmt.Errorf("open DM with user: %w", appErr)
	}

	info, appErr := p.API.UploadFile([]byte(manifest), dm.Id, "alertmanager-config.yaml")
	if appErr != nil {
		return fmt.Errorf("upload CRD manifest to DM: %w", appErr)
	}

	var msg strings.Builder
	msg.WriteString(fmt.Sprintf("Assembled **%d AlertmanagerConfig(s)** + their Secret(s) for this channel (Prometheus Operator, v1alpha1).\n\n", crCount))
	msg.WriteString(fmt.Sprintf("Review `alertmanager-config.yaml`, then apply into the `%s` namespace:\n\n", namespace))
	msg.WriteString(fmt.Sprintf("```\nkubectl apply -n %s -f alertmanager-config.yaml\n```\n", namespace))
	msg.WriteString("\nThe Secret carries the webhook URL — this message and its files are auto-deleted after the configured TTL. See the [Kubernetes guide](" + p.helpPageURL("KUBERNETES.md") + ").")

	fileIds := []string{info.Id}
	if rules != nil {
		if id := p.attachRules(dm.Id, rules); id != "" {
			fileIds = append(fileIds, id)
			msg.WriteString(rules.section())
		}
	}

	post := &model.Post{
		UserId:    p.BotUserID,
		ChannelId: dm.Id,
		Message:   msg.String(),
		FileIds:   fileIds,
	}
	created, appErr := p.API.CreatePost(post)
	if appErr != nil {
		return fmt.Errorf("post to DM: %w", appErr)
	}
	p.trackYAMLForAutoDelete(created.Id)
	return nil
}
