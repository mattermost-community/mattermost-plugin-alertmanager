package main

import (
	"fmt"
	"slices"
	"strings"
)

// CRD (Prometheus Operator AlertmanagerConfig) rendering — the `crd` format
// counterpart to the file (alertmanager.yml) output. The notification body
// (color/title/text + inline quick diagnostics) is the SAME receiverBodyTemplate
// the file renderer uses, re-indented to the deeper AlertmanagerConfig nesting,
// so the two formats can never drift. See docs/KUBERNETES.md and
// docs/COMPATIBILITY.md. Targets AlertmanagerConfig v1alpha1
// (TargetAlertmanagerConfigAPIVersion).

// crdBodyIndent shifts the shared body from the file format's column (keys at 6
// spaces, block scalars at 8) to the CRD's deeper nesting (10 / 12). The CRD
// receiver fields sit under spec.receivers[].slackConfigs[] — four columns
// deeper than the file's top-level receivers list.
const crdBodyIndent = "    "

// crdQuickDiagIndent is the CRD equivalent of yamlBlockIndent (8 spaces) for the
// text: block scalar — four deeper, matching crdBodyIndent.
const crdQuickDiagIndent = "            "

// crdReceiverHeader is the CRD receiver's leading fields: the slackConfigs
// shape with a Secret-referenced apiURL (an AlertmanagerConfig cannot inline the
// webhook URL the way the file format's api_url can). receiverBodyTemplate is
// appended after this, supplying color/title/text.
const crdReceiverHeader = `    - name: {{NAME}}
      slackConfigs:
        - apiURL:
            name: {{SECRET}}
            key: url
          channel: '{{CHANNEL}}'
          sendResolved: true
          username: 'alertmanagerbot'
          iconURL: '{{ICON_URL}}'
`

// crdFallbackReceiver is the synthesized catch-all receiver the parent route
// points at. Unlike a per-runbook receiver it has no runbook context, so it
// gets a deliberately simple body (no severity color/diagnostics, and a title
// that says so) rather than the rich per-runbook template with an empty runbook
// link. One is emitted per group (per AlertmanagerConfig).
const crdFallbackReceiver = `    - name: {{NAME}}
      slackConfigs:
        - apiURL:
            name: {{SECRET}}
            key: url
          channel: '{{CHANNEL}}'
          sendResolved: true
          username: 'alertmanagerbot'
          iconURL: '{{ICON_URL}}'
          title: '[{{ .Status | toUpper }}:{{SAN_TITLE_ALERTNAME}}] (no runbook-specific template)'
          text: |-
            {{ range .Alerts -}}
            **Alert:** {{SAN_ALERTNAME}}{{ if .Labels.severity }} - {{SAN_SEVERITY}}{{ end }}{{ "\n" }}
            {{- if .Annotations.description }}**Description:** {{SAN_DESCRIPTION}}{{ "\n" }}{{ end -}}
            {{- range .Labels.SortedPairs }}{{ "\n" }}  • **{{SAN_LABELNAME}}:** ` + "`{{SAN_LABELVALUE}}`" + `{{ end }}
            {{ end -}}
`

// crdEnvelope is the AlertmanagerConfig wrapper. {{API_VERSION}} is filled from
// TargetAlertmanagerConfigAPIVersion so the emitted apiVersion tracks the single
// source of truth in crd_versions.go.
const crdEnvelope = `apiVersion: {{API_VERSION}}
kind: AlertmanagerConfig
metadata:
  name: {{CR_NAME}}
  namespace: {{NAMESPACE}}
  labels:
    # Any label works while alertmanagerConfigSelector is match-all ({});
    # kept for clarity and in case the selector is ever narrowed.
    alertmanager-config: "true"
spec:
  route:
    # Top-level receiver is the fallback for any alert in this group that
    # lacks a sub-route below — never let a matched alert vanish silently.
    receiver: {{FALLBACK}}
    # Gate on the group's known alerts (not runbook=~".+", which leaks other
    # categories in). Update alongside routes: below.
    matchers:
{{PARENT_MATCHERS}}
    # alertname alone merges every pod into one post. namespace and pod
    # split those. Alerts that do not carry the labels stay one group,
    # because the missing values are empty for every instance.
    groupBy: ["alertname", "namespace", "pod"]
    groupWait: 30s
    groupInterval: 5m
    repeatInterval: 4h
{{ROUTES_BLOCK}}  receivers:
{{RECEIVERS}}`

// crdReceiverSpec is one receiver to render into an AlertmanagerConfig.
type crdReceiverSpec struct {
	slug              string // runbook base slug (the route matcher value)
	name              string // full receiver name (<slug>--<team>-<channel>)
	secretName        string // K8s Secret holding the webhook URL
	channel           string // destination channel (with or without leading #)
	runbookDefaultURL string // plugin-hosted runbook fallback URL
	iconURL           string // bot avatar URL
	kind              receiverKind
	mmNamespace       string // pack receivers only; see alertConfig.MMNamespace
}

func (m packMatcher) matchType() string {
	if m.regex {
		return "=~"
	}
	return "="
}

// crdParentMatchers renders matchers in the block form the parent route uses.
func crdParentMatchers(matchers []packMatcher) string {
	var b strings.Builder
	for _, m := range matchers {
		fmt.Fprintf(&b, "      - name: %s\n        value: %q\n        matchType: %q\n", m.name, m.value, m.matchType())
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// crdFlowMatchers renders matchers in the one-line form sub-routes use.
func crdFlowMatchers(matchers []packMatcher) string {
	parts := make([]string, len(matchers))
	for i, m := range matchers {
		parts[i] = fmt.Sprintf("{name: %s, value: %q, matchType: %q}", m.name, m.value, m.matchType())
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// indentBlock prefixes every non-empty line of s with prefix. Blank lines stay
// blank so YAML block scalars aren't polluted with trailing whitespace.
func indentBlock(s, prefix string) string {
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		if ln != "" {
			lines[i] = prefix + ln
		}
	}
	return strings.Join(lines, "\n")
}

// renderCRDReceiver renders one entry for an AlertmanagerConfig spec.receivers
// list. The header carries the CRD-shaped fields (Secret-backed apiURL, camel
// case), then the shared receiverBodyTemplate — re-indented and with its
// runbook/diagnostics placeholders filled exactly as renderReceiverYAML does.
func renderCRDReceiver(spec crdReceiverSpec) string {
	channel := spec.channel
	if !strings.HasPrefix(channel, "#") {
		channel = "#" + channel
	}

	header := strings.NewReplacer(
		"{{NAME}}", spec.name,
		"{{SECRET}}", spec.secretName,
		"{{CHANNEL}}", channel,
		"{{ICON_URL}}", spec.iconURL,
	).Replace(crdReceiverHeader)

	// Same body as the file format, shifted to the CRD's nesting depth. Fill
	// {{RUNBOOK_SECTION}} BEFORE re-indenting so its continuation lines pick up
	// the CRD body indent uniformly. Custom receivers omit the runbook fallback.
	body := strings.Replace(receiverBodyTemplate, "{{RUNBOOK_SECTION}}", runbookSection(spec.runbookDefaultURL, spec.kind), 1)
	body = indentBlock(body, crdBodyIndent)
	// Custom receivers carry no runbook content (Custom is authoritative), so skip
	// the diagnostics lookup — see the matching guard in renderReceiverYAMLForKind.
	diagText := quickDiagnosticsFor(spec.slug, spec.kind, crdQuickDiagIndent)
	body = strings.NewReplacer(
		"{{QUICK_DIAGNOSTICS}}", diagText,
	).Replace(body)
	// Expand {{SAN_*}} after the runbook section is inlined (same reason as the
	// file renderer: Replacer doesn't rescan replacement text), so CRD output
	// sanitizes attacker-controlled fields identically to the file format.
	body = sanitizerReplacer.Replace(body)

	return header + body
}

// renderCRDFallbackReceiver renders the synthesized catch-all receiver with the
// simple crdFallbackReceiver body (no runbook-specific color/diagnostics).
func renderCRDFallbackReceiver(spec crdReceiverSpec) string {
	channel := spec.channel
	if !strings.HasPrefix(channel, "#") {
		channel = "#" + channel
	}
	return sanitizerReplacer.Replace(strings.NewReplacer(
		"{{NAME}}", spec.name,
		"{{SECRET}}", spec.secretName,
		"{{CHANNEL}}", channel,
		"{{ICON_URL}}", spec.iconURL,
	).Replace(crdFallbackReceiver))
}

// renderAlertmanagerConfig assembles a full AlertmanagerConfig for one group of
// receivers that share a webhook/channel (the plugin's one-shared-webhook-per-
// group model). fallback is a synthesized catch-all receiver (already included
// in specs) that the parent route points at. The parent =~ matcher enumerates
// the group's slugs so this CR only claims its own alerts.
func renderAlertmanagerConfig(crName, namespace, fallbackReceiver string, specs []crdReceiverSpec) string {
	var subroutes, receivers strings.Builder
	slugs := make([]string, 0, len(specs))
	var customNames []string
	var packParent []packMatcher

	for _, s := range specs {
		// The fallback receiver (no runbook slug) gets no sub-route and a
		// simple body — it is only the parent route's catch-all.
		if s.slug == "" {
			receivers.WriteString(renderCRDFallbackReceiver(s))
			continue
		}
		if s.kind == kindPack {
			matchers, err := packMatchers(alertConfig{MMNamespace: s.mmNamespace})
			if err != nil {
				continue
			}
			packParent = mergePackParent(packParent, matchers)
			fmt.Fprintf(&subroutes,
				"      - matchers: %s\n        receiver: %s\n        continue: true\n",
				crdFlowMatchers(matchers), s.name)
			receivers.WriteString(renderCRDReceiver(s))
			continue
		}
		if s.kind == kindCustom {
			// Custom (add-custom) receiver: no runbook label, so emit NO auto
			// matcher and keep it OUT of the parent =~ gate. The receiver is still
			// defined; the commented stub is emitted after the loop, once we know
			// whether routes: is the empty array (which changes the instruction).
			customNames = append(customNames, s.name)
			receivers.WriteString(renderCRDReceiver(s))
			continue
		}
		slugs = append(slugs, s.slug)
		fmt.Fprintf(&subroutes,
			"      - matchers: [{name: runbook, value: \"%s\", matchType: \"=\"}]\n        receiver: %s\n        continue: true\n",
			s.slug, s.name)
		receivers.WriteString(renderCRDReceiver(s))
	}

	// Emit commented, ready-to-uncomment sub-route stubs for any custom receivers.
	// The instruction differs by context: in a custom-only group `routes:` is the
	// empty array `[]` (schema validity), so the operator must switch it back to
	// `routes:` before adding a list item — spell that out so uncommenting a stub
	// can't silently produce invalid YAML.
	if len(customNames) > 0 {
		if len(slugs) == 0 {
			subroutes.WriteString("      # Custom (non-runbook) receivers only — `routes:` is the empty array `[]`\n")
			subroutes.WriteString("      # below (schema validity). To route to one, change `routes: []` to\n")
			subroutes.WriteString("      # `routes:`, uncomment a block, set its matchers, AND widen the parent\n")
			subroutes.WriteString("      # route's matchers above to admit those labels:\n")
		} else {
			subroutes.WriteString("      # Custom (non-runbook) receivers below have no matcher generated. Uncomment\n")
			subroutes.WriteString("      # a block, set its matchers, and widen the parent route's matchers to admit them:\n")
		}
		for _, name := range customNames {
			fmt.Fprintf(&subroutes,
				"      #  - matchers: [{name: alertname, value: \"MyCustomAlert\", matchType: \"=\"}]\n"+
					"      #    receiver: %s\n      #    continue: true\n", name)
		}
	}

	// Gate the parent route on the group's runbook slugs. A custom-only group has
	// no runbook slugs, which would yield "^()$" — and because Alertmanager treats
	// an absent `runbook` label as "", that empty regex matches EVERY non-runbook
	// alert and dumps it into this group's fallback receiver (broad auto-routing).
	// Use a sentinel no real slug (nor an absent label) can match, so the CR stays
	// inert until the operator wires a route for the custom receiver.
	parentMatch := "^__mm_no_runbook_routes__$"
	if len(slugs) > 0 {
		parentMatch = "^(" + strings.Join(slugs, "|") + ")$"
	}
	parent := []packMatcher{{name: "runbook", value: parentMatch, regex: true}}
	// A pack has no runbook label, so its CR gates on the pack's alert names.
	if packParent != nil {
		parent = packParent
	}

	// Emit the routes: key. With live sub-routes, list them under `routes:`. A
	// custom-only group has none — emit an explicit empty array (the schema types
	// spec.route.routes as an array; a comment-only body would decode to null and
	// fail schema validation) and keep the editable stub as trailing comments.
	routesBlock := "    routes:\n" + subroutes.String()
	if len(slugs) == 0 && packParent == nil {
		routesBlock = "    routes: []\n" + subroutes.String()
	}

	return strings.NewReplacer(
		"{{API_VERSION}}", TargetAlertmanagerConfigAPIVersion,
		"{{CR_NAME}}", crName,
		"{{NAMESPACE}}", namespace,
		"{{FALLBACK}}", fallbackReceiver,
		"{{PARENT_MATCHERS}}", crdParentMatchers(parent),
		"{{ROUTES_BLOCK}}", routesBlock,
		"{{RECEIVERS}}", receivers.String(),
	).Replace(crdEnvelope)
}

// mergePackParent keeps the parent route's matchers common to every pack
// receiver in the CR: a namespace matcher stays only if they all share it.
func mergePackParent(parent, next []packMatcher) []packMatcher {
	if parent == nil {
		return next
	}
	return slices.DeleteFunc(slices.Clone(parent), func(m packMatcher) bool {
		return !slices.Contains(next, m)
	})
}

// renderWebhookSecret renders the companion Secret an AlertmanagerConfig's
// slackConfigs.apiURL references. Must live in the same namespace as the CR.
func renderWebhookSecret(secretName, namespace, webhookURL string) string {
	return fmt.Sprintf(`apiVersion: v1
kind: Secret
metadata:
  name: %s
  namespace: %s
stringData:
  url: %q
`, secretName, namespace, webhookURL)
}
