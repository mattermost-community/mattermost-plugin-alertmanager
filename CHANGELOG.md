# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [1.6.0](https://github.com/mattermost-community/mattermost-plugin-alertmanager/compare/v1.5.0...v1.6.0) (2026-12-01)

### Features

* Runbooks for the 17 Mattermost pack alerts (15 per-install alerts plus the two Postgres pod alerts), under `runbooks/mattermost-operator/`. The `mattermost-server` receiver now links each post to its alert's runbook and shows the runbook's first diagnostic command. An alert's own `runbook_url` annotation still wins. Existing `mattermost-server` receivers keep the old template until you run `format export` (`format export crd` for an AlertmanagerConfig) and apply the receiver again.
* Quick diagnostics can use the `<installation_mattermost_com_installation>` placeholder.
* `MattermostHighHTTPAuthErrorRate`: more than 20% of an install's API requests answered 401 or 403 for 10 minutes, above 1 such request a second. Token replay, permission probing and a broken SSO proxy never reach the login endpoint, so `MattermostLoginFailureSpike` missed them. Existing `mattermost-server` routes match it only after you run `format export` and apply the receiver again.
* Pack thresholds are flags on `config add` and `format rules`: `mm-http-error-percent`, `mm-http-min-rps`, `mm-auth-error-percent`, `mm-auth-min-rps`, `mm-login-failure-percent`, `mm-login-min-failures`, `mm-login-spray-failures`, `mm-cpu-limit-percent`, `mm-memory-limit-percent` and `mm-db-replica-lag-seconds`. Percents take 1 to 99 and the login counts 1 or more; an empty or repeated flag is an error. The runbooks name the flag for each threshold.

### Changed

* The pack is its own PrometheusRule per namespace, `mattermost-alertmanager-rules-mattermost-<ns>`, so packs for two installs on one cluster no longer overwrite each other. The crd file also carries `mattermost-alertmanager-rules-mattermost` with the group's five rules, the same for every namespace, which replaces the merged object of earlier versions in place. A plain rules file now has the per-namespace name: delete `mattermost-alertmanager-rules-mattermost.yaml` from an earlier version. The pack's group names end in the namespace (`mattermost.availability.<ns>`), so two installs' packs can share one plain rules file.
* The `mattermost` group's five rules count per namespace. Summed across the cluster, a busy healthy install hid a broken one in another namespace, and the alert did not say which install it was.
* With `mm-namespace`, the group's login failure, WebSocket drop and 5xx error rate rules are no longer dropped. They skip any namespace whose pack sees its install (the pack records `mattermost_alertmanager:pack_namespace` from that install's `up` series), so other installs on the cluster keep those alerts and the pack's install still pages once. A pack with a wrong `mm-name`, or without the installation label on the series, does not mute them.
* The pack no longer describes itself as the Mattermost Operator's rules. It works with any released operator.
* Pack receivers store their `mm-namespace`. The pack's route and silences match `namespace="<ns>"`, so two installs' packs on one Alertmanager stay in their own channels. Pack receivers from earlier versions match every namespace until you remove them and run `config add` again; `config view` and the plain routes from `format export` flag them.
* The pack's route and silences match `runbook=""`, so the group's `MattermostWebSocketDrop`, which shares a name with the pack's, no longer posts in the pack's channel too. Re-export and apply the pack receiver to pick this up.
* `MattermostHighLoginFailures` waits 2 minutes (`for: 2m`) before firing, so one burst of retries does not page.
* The `mattermost` group's summaries drop the namespace cleanly when an alert has none, with no double space.

### Security

* Quick-diagnostic commands strip leading dashes from label values. A forged alert with `pod="-shttps://attacker"` could otherwise turn a pasted `kubectl get pod -n <ns> <pod>` into `--server https://attacker` and send the engineer's token there.
* Characters in the SiteURL path that break markdown links, Alertmanager templates or quoted YAML (``( ) { } < > ' " ` \``, spaces, any non-ASCII such as U+2028) are percent-encoded before the SiteURL goes into runbook, icon, help, webhook and inventory links, and an internationalized host is converted to punycode: `https://chat.bücher.de/o'brien` becomes `https://chat.xn--bcher-kva.de/o%27brien`. A SiteURL that still is not safe (an invalid host, control characters, or `?` and `#`, since every link appends a path) is replaced by the `CHANGE-ME` placeholder (`/alertmanager about` hides the inventory link), and the plugin logs one warning per bad value. IPv6 hosts such as `https://[::1]:8065` are still accepted.
* The help and runbook pages no longer render raw HTML from their markdown sources. None of the shipped pages used it; the screenshot notes in the quickstart source no longer ship as HTML comments.
* CI pins the promtool image by digest as well as tag.

### Bug Fixes

* The header comment of the full PrometheusRule download (`format rules crd`) and of the first object in a pack file named the wrong file in its `kubectl apply` line.
* `MattermostHighHTTPErrorRate` counts 5xx responses only. Before, every application error counted, so expired sessions (401) and stale clients (404) paged. The request-rate floor (`mm-http-min-rps`) now counts API requests only, without WebSocket upgrades. Rules applied from an earlier version keep paging on 4xx until you run `format rules mattermost mm-namespace=<ns>` (`format rules mattermost crd mm-namespace=<ns>` for a PrometheusRule) and apply them again.
* `MattermostLoginFailureSpike` also fires on more than 50 failed logins in 15 minutes, whatever the share (`mm-login-spray-failures`). On a busy server, normal logins kept a slow password spray under the 50% ratio, so it never paged.

### Documentation

* The alert catalog lists all 17 pack alerts with their runbooks. `MattermostServerDown` fires when one pod's metrics endpoint is unscrapable, not when every pod is down.

### Dependencies

* **go:** `github.com/mattermost/mattermost/server/public` 0.4.4 to 0.6.1, `github.com/prometheus/alertmanager` 0.34.1 to 0.35.1, `github.com/prometheus/common` 0.72.1 to 0.74.0, `golang.org/x/net` v0.63.0 now a direct dependency, AWS SDK v2 minor updates
* **actions:** `actions/setup-go` 7.0.0 to 7.1.0, `github/codeql-action` 4.39.1 to 4.39.5, `softprops/action-gh-release` 3.0.3 to 3.0.4, `anchore/scan-action` 7.4.2 to 7.4.3

## [1.5.0](https://github.com/mattermost-community/mattermost-plugin-alertmanager/compare/v1.4.17...v1.5.0) (2026-11-03)

> **⚠️ BREAKING — command syntax.** Every `--flag` is gone. Switches are now bare words
> (`force`, `prune`, `overdue`, `end-to-end`, `simulate`, `webhook-test`) and values are
> `key=value` (`namespace=`, `webhook-host=`, `severity=`). The old `--` spellings are
> rejected with a message showing the new form. `config export`, `config diff` and `rules`
> now reply with a pointer to the `format` group. Update any saved runbooks or scripts.

> **⚠️ BREAKING — silences are system admin only.** An Alertmanager silence applies to
> every channel on that Alertmanager, so `silence create` and `silence expire` now need
> a system admin. Team admins who silenced alerts from their own channel get a denial.
> `silence list` is unchanged.

> **⚠️ BREAKING — no basic auth to Alertmanager.** The per-receiver `user`/`password`
> fields are removed. The plugin expects an Alertmanager API it can reach without
> credentials, such as an in-cluster Service URL. Entries that still carry the old keys
> load normally, and the credentials are dropped on the next write.

> **⚠️ Behavior change — webhook override settings are opt-in.** The plugin no longer
> turns on Mattermost's server-wide `EnablePostUsernameOverride` and
> `EnablePostIconOverride` at activation. Turn them on in System Console → Integrations
> → Integration Management, or enable the new `EnableIntegrationOverrides` plugin
> setting. Until then, alert posts show the name or picture of the sysadmin who ran
> `config add`, and `config add` says which. The setting takes effect when saved and
> keeps both toggles on while it is on. Installs where the plugin already turned
> them on are unaffected.

### Features

* `/alertmanager format` command group: `format export [standard|crd]` (this channel's config and rules), `format diff [standard|crd]` (Alertmanager config only, sysadmin) and `format rules`.
* `format rules <group|runbook|all> [standard|crd]` sends only one group's rules (or one runbook's) as a PrometheusRule named `mattermost-alertmanager-rules-<group>`, the same object `config add` sends. Without a group you still get all 36.
* `mattermost` target: `config add <am-url> mattermost [crd] [mm-namespace=<ns>] [mm-name=<cr>]` creates the five Mattermost runbook receivers. With `mm-namespace` it also creates one `mattermost-server` receiver for the 13 alerts the Mattermost Operator generates, with one merged PrometheusRule (16 alerts) for that install. `config remove mattermost force` removes both. The pack also includes `MattermostWebSocketDrop`, scoped to the install. `mm-db-replicas=true` adds `MattermostDBReplicaLag`, which stays off by default because Mattermost only reports replica lag once `SqlSettings.ReplicaLagSettings` holds a lag query per replica. `mm-postgres-pod=true` adds `MattermostPostgresPodNotReady` and `MattermostPostgresPodCrashLooping` for a Postgres that runs as pods in the Mattermost namespace (plugin-only, no operator counterpart). With `mm-namespace` the group's own WebSocket drop and login failure rules are left out so each signal alerts once. The pack mirrors the Mattermost Operator's draft monitoring PR; drop it if the operator ships these rules. The operator rules match `namespace` and the `installation.mattermost.com/installation` pod label instead of the scraped Service name, so they work whichever Service Prometheus scrapes. The ServiceMonitor must copy that label with `podTargetLabels`.
* Receivers carry an explicit kind (`runbook`, `custom` or `pack`). Entries saved by earlier versions keep working with no migration.
* Config and Prometheus rules arrive in one DM for `config add` and `format export`, in both standard and CRD formats.
* Channel-scoped `format diff` with Prometheus Operator CRD auto-detect.
* Autocomplete shows one option at a time after `config add` and `format rules`, `config validate` lists only the groups present in the channel, and every command accepts a trailing `help` with typeahead.
* Docs: kube-prometheus-stack control-plane alerts and the `release` label selector gotcha.

### Security

* `silence expire` only ends silences created from the calling channel with `silence create`. A team admin can no longer end another team's silence on a shared Alertmanager. Silences created before this version have no record and must be ended in Alertmanager.
* The Alertmanager runbook link in chat messages only follows `http(s)://` URLs. Any other `runbook_url` falls back to the plugin runbook, or to no link for a custom receiver.
* `silence list` shows only the silences that apply to the channel. `silence create <alert>` is limited to alerts the channel's receivers carry, and `all` and the `mattermost` group also cover the operator alerts.
* Every command is authorized in one place, before it runs. `format diff`, `silence create`, `silence expire` and the `admin` commands are system admin only, and `config`, `format export` and `format rules` verbs need a team admin.
* The image-registry allowlist entries go into generated rules only for team admins, and the blocked-address and suggested-CIDR detail of an Alertmanager connection error is shown only to system admins.
* Autocomplete requests are capped in size, and the runbook list is read once.
* Alertmanager errors in chat no longer name the resolved IP and port for anyone but system admins, and `config validate webhook-test` no longer names the webhook host for team admins. The full text goes to the plugin log.
* Dependency updates (x/net 0.61, x/crypto 0.58, otel, grpc 1.85, alertmanager 0.34.1, goldmark 1.8.7) and pinned GitHub Actions bumps. The standing `GO-2026-5932` finding stays open on purpose.

### Performance

* A channel's Alertmanagers are called concurrently, up to 8 at once, for `alerts`, `silence list`, `silence create` and the inventory page. Each call shares one 15-second budget across its retries, and an Alertmanager that fails 3 times in a row is skipped for 30 seconds.

### Bug Fixes

* The background webhook check runs every 30 minutes instead of every 5, with up to 4 checks at once and a 2-minute budget. A check that runs out of budget is picked up where it stopped, so every webhook is still checked. The expired-YAML sweep runs every 15 minutes. `admin repair` uses the same budget with its own place, so a rerun continues where the last one stopped. It says how many webhooks it did not reach in time and how many returned an error, instead of reporting none orphaned. `/alertmanager about` and the inventory page show when the last orphan check ran next to its pruned count.

* Removed the license-expiry alert and its runbook. Mattermost has no license-expiry metric, so the rule never fired.
* The Mattermost API latency, DB latency, error-rate and login-failure rules and runbooks now use the metrics Mattermost exports (`mattermost_api_time_*`, `mattermost_db_store_time_*`, `mattermost_login_logins_fail_total`). The old names matched nothing, so those alerts never fired. The docs name `MetricsSettings.Enable`, and no longer tell you to add hosts to `AllowedUntrustedInternalConnections`, which the plugin does not need.
* `config rotate all overdue` lists each receiver whose old webhook could not be deleted, instead of saying the old URLs are dead. Group and bulk rotation say when the YAML DM failed and point to `format export`.
* When the `config add` DM fails, the inline copy includes the routes, and the config lock is no longer held while the DM is sent.
* `format export` for a channel with both runbook and Mattermost operator receivers says the operator rules are left out and how to get them.
* `MattermostPostgresPodNotReady` no longer fires for a finished backup Job pod.
* `PersistentVolumeFull` join and the Bitnami registry allowlist for `UnexpectedContainerImage`, with promtool unit tests. The join also works when two kubelets report the same claim.
* The sample `MattermostWebSocketDrop` compares connection totals per namespace and job, so it fires when a replaced pod comes back with fewer connections.
* `format export crd` names each channel's PrometheusRule `mattermost-alertmanager-rules-<team>-<channel>-<hash>`. Before, look-alike names such as `ops-a`/`b` and `ops`/`a-b` produced the same object and one channel's export overwrote the other's. After you apply the new export, delete the old `mattermost-alertmanager-rules-<team>-<channel>` object, or Prometheus evaluates both and the alerts fire twice.
* SSRF hints and channel-scoped diff matching are more precise.

### Internal

* Commands run through one registry that parses, authorizes and runs each verb.
* `cmd_scaffold.go`, `cmd_lifecycle.go` and `admin_inventory.go` are split into files of a few hundred lines. `handleAdd` and the inventory page are built from small stage functions, and the inventory page markup lives in `inventory.html`.

## [1.4.17](https://github.com/mattermost-community/mattermost-plugin-alertmanager/compare/v1.2.0...v1.4.17) (2026-08-20)

Rolls up the `add-custom` feature (previously drafted as 1.3.0, never tagged) plus a
broad round of hardening and reliability work. Versions 1.3.x–1.4.16 were internal
development bumps and were never released as tags.

> **⚠️ BREAKING — action required for an in-cluster Alertmanager.** The plugin now
> restricts which network destinations it will contact for Alertmanager: **non-public
> (private / in-cluster) addresses must be explicitly allowlisted**. If your
> Alertmanager is reachable only on a private or in-cluster IP (e.g.
> `alertmanager.monitoring.svc.cluster.local`), set the new **`AlertManagerAllowedCIDRs`**
> setting (System Console → Plugins → Alertmanager) to its network — the Service
> ClusterIP as a `/32`, or your Kubernetes Service CIDR — **before or right after
> upgrading**, or Alertmanager calls (`alerts` / `status` / `validate` / inventory) will
> be refused as an un-allowlisted destination. A publicly-routable Alertmanager needs
> no change.

### Features

* `/alertmanager add-custom <team> <channel> <am-url> <name>` — create a generic (non-runbook) receiver named `<name>--<team>-<channel>` with its own webhook, for custom alerts that don't map to a shipped runbook. No `runbook=` route is generated; `/alertmanager export` includes a commented matcher stub you wire manually. See `/alertmanager docs configuration`.
* `--private` on `/alertmanager add` / `add-custom` — create the destination channel as private when it doesn't already exist.
* `/alertmanager metrics-token generate|reveal` — manage the bearer token for the Prometheus `/metrics` endpoint from chat.
* High availability: receiver-list changes propagate across cluster nodes, so `list` / `export` / scope checks stay consistent on every node.
* `/alertmanager repair` (system admin) — rebuild the receiver list if its stored value ever becomes unreadable.
* Autocomplete: suggest the Prometheus Operator Alertmanager URL; load the channel list for `add-custom`.
* Mattermost incoming webhooks are named to mirror the receiver format (`<base>--<team>-<channel>`) for easy identification in System Console.

### Hardening & reliability

* A broad set of internal hardening and robustness improvements across input handling, configuration storage, outbound network calls, authorization scoping, and multi-node consistency. The new `AlertManagerAllowedCIDRs` setting (see the migration note above) is the only operator-visible change.

### Bug Fixes

* `rotate`: report all overdue members when a shared-webhook group rotation fails; dedup group double-rotation in `rotate --overdue`.
* `validate`: pad the synthetic firing alert's TTL past `group_wait` so the end-to-end delivery check works.
* `inventory`: parse operator column-0 receiver dashes in the Alertmanager config.
* Alertmanager HTTP client swap made race-free; response bodies closed on retry.

## [1.2.0](https://github.com/mattermost-community/mattermost-plugin-alertmanager/compare/v1.1.0...v1.2.0) (2026-08-12)


### Features

* Prometheus Operator (CRD) deployment support: `--format=crd` on `/alertmanager add` and `/alertmanager export` emits an `AlertmanagerConfig` (v1alpha1) + Secret to `kubectl apply`, with `--namespace=` (default `monitoring`). Generated CRDs are schema-validated offline in CI via kubeconform. See `/alertmanager docs kubernetes`.
* recognize CRD-managed receivers as healthy in the inventory and `/alertmanager validate`: receiver-name matching now strips the Prometheus Operator's `<namespace>/<config>/` prefix, so operator-managed receivers show `OK · via operator` instead of "Not in AM YAML"


### Bug Fixes

* validate the user-supplied `--namespace` on `add`/`export` — reject non-RFC-1123 values before they reach generated manifests
* bump grpc and golang.org/x/text to clear HIGH CVEs


### Dependencies

* group Dependabot security updates into one PR per run; bump the go-minor-patch, goldmark, and GitHub Actions groups

## [1.1.0](https://github.com/mattermost-community/mattermost-plugin-alertmanager/compare/v1.0.6...v1.1.0) (2026-07-14)


### Features

* expand the alert catalog to 30 runbooks with a new security category
* complete the sample Prometheus rules to 31 rules covering all 30 runbooks, and validate them in CI with `promtool check rules`
* ship the sample rules in-plugin — a browsable HTML page plus raw download — surfaced via a new `/alertmanager rules` command and a System Console link
* add a WebhookHost preset dropdown (Docker Desktop / Kubernetes / custom) and three hover-able `am-url` autocomplete suggestions on `/alertmanager add`
* admin route-tester: show the severity field only in end-to-end mode, and add a by-team scope dropdown that cascades the channel list
* trim System Console settings help text to one sentence each


### Bug Fixes

* team-qualify receiver names (`<slug>--<team>-<channel>`) so same-named channels in different teams no longer collide or misroute


## [1.0.6](https://github.com/mattermost-community/mattermost-plugin-alertmanager/compare/v1.0.5...v1.0.6) (2026-07-06)


### Dependencies

* **actions:** bump anchore/scan-action from 5.2.0 to 7.4.0 ([f3ace25](https://github.com/mattermost-community/mattermost-plugin-alertmanager/commit/f3ace259f01a28ebd1afafc807a6cfac9bc5d735))
* **actions:** bump actions/upload-artifact from 4.4.3 to 7.0.1 ([35a5da5](https://github.com/mattermost-community/mattermost-plugin-alertmanager/commit/35a5da5f99ef125c3991e54359d59a2c90bec862))
* **actions:** bump actions/setup-go from 5.5.0 to 6.5.0 ([8693c64](https://github.com/mattermost-community/mattermost-plugin-alertmanager/commit/8693c64e9ccaaabd1fe673abea21f84c2e2b749c))
* **actions:** bump googleapis/release-please-action from 4.2.0 to 5.0.0 ([4590003](https://github.com/mattermost-community/mattermost-plugin-alertmanager/commit/459000386b7e567c28cebbd557b002d55e2d3645))
* **actions:** bump the actions-minor-patch group with 5 updates ([c0035e0](https://github.com/mattermost-community/mattermost-plugin-alertmanager/commit/c0035e0ee80bf7d250a2718b74816d89299e7022))
* **go:** bump the go-minor-patch group with 2 updates ([70ff7f0](https://github.com/mattermost-community/mattermost-plugin-alertmanager/commit/70ff7f0dc2d09bfc4064e5925357b8c432eea0ff))
* bump golang.org/x/net from 0.54.0 to 0.55.0 in /build ([646f9ae](https://github.com/mattermost-community/mattermost-plugin-alertmanager/commit/646f9ae0773a51e9ec9b213ab7aedfb68905a347))

## [1.0.5](https://github.com/christopherfickess/mattermost-plugin-alertmanager/compare/v1.0.4...v1.0.5) (2026-06-30)


### Bug Fixes

* migrate to prometheus/alertmanager v0.33 API surface ([64dce85](https://github.com/christopherfickess/mattermost-plugin-alertmanager/commit/64dce850168a54acba76512c9b52ac12e17272d8))


### Dependencies

* **actions:** bump golangci/golangci-lint-action ([2f14ec5](https://github.com/christopherfickess/mattermost-plugin-alertmanager/commit/2f14ec5829bf9e29eaa1d47de07495ad8f6b41e7))
* **actions:** bump softprops/action-gh-release from 2.3.2 to 3.0.1 ([32e18a6](https://github.com/christopherfickess/mattermost-plugin-alertmanager/commit/32e18a6b3602b28714046c0f1bcf06bd1727d188))
* **actions:** bump the actions-minor-patch group across 1 directory with 4 updates ([766a456](https://github.com/christopherfickess/mattermost-plugin-alertmanager/commit/766a456d51c42db186283889433161bfbcf0096a))

## [1.0.4](https://github.com/christopherfickess/mattermost-plugin-alertmanager/compare/v1.0.3...v1.0.4) (2026-06-30)


### Chores

* release 1.0.4 ([dca70a8](https://github.com/christopherfickess/mattermost-plugin-alertmanager/commit/dca70a8b00284f503d9a65387e9953e8619610bf))

## [Unreleased]

## [1.0.3] - 2026-06-12

Webhook consolidation. `/alertmanager add` now creates **one shared
Mattermost webhook per group** instead of one per receiver. A
`/alertmanager add ... compute` invocation that previously minted 6
Mattermost webhooks now mints 1, with all 6 receivers' `slack_configs`
blocks pointing at the same `api_url`. Each receiver keeps its own
runbook-specific text template — only the webhook URL is shared.

Same security posture: a leaked webhook URL grants post-as-bot
permission to the channel, which is identical whether the channel is
served by 1 or 20 webhooks. The blast radius doesn't change; the
secret count drops 20x in the worst case.

### Added

- **`--severity` flag on `/alertmanager validate --end-to-end`.**
  Controls which severity the synthetic alert is fired at. Accepted
  values: `warning` (default), `critical`, `info`, or `all`.
  `--severity=all` fires four synthetic alerts per receiver
  (warning + critical + info + resolved) so an operator can visually
  verify every render path — sidebar color mapping, the new
  `[SEVERITY:AlertName]` title shape, and the `[✓ RESOLVED:]`
  variant — in one command. The resolved alert is fired with
  `endsAt` in the past so AM immediately routes the resolved
  notification path.
- **`all` option in the `/admin/inventory` severity dropdown.**
  Same multi-fire behavior as the slash command; pick `all` when
  running end-to-end mode to verify the visual matrix from the
  admin form.
- **Individual-slug add path.** `/alertmanager add <team> <channel>
  <am-url> high-cpu-usage` now works — creates one receiver + one
  dedicated webhook for that runbook. Previously the `[target]` arg
  only accepted category set names; now it also accepts any runbook
  slug. Webhook display name follows `Alertmanager: <slug>--<channel>`.
- **Group webhook semantics.** Category-set adds (`compute`,
  `database`, etc.) and `all` create a single Mattermost webhook
  named `Alertmanager: <group>--<channel>`. Every receiver in the
  group's `slack_configs` block uses the same `api_url`.
- **`GroupName` field on `alertConfig`.** Persists the unit (set
  keyword or runbook slug) the receiver was created under. Drives
  the refcount-aware webhook lifecycle.

### Changed

- **Alert post title format rewritten.** Old:
  `[FIRING:1] HighCPUUsage (namespace=billing, pod=api-7d9-2xfgs)`.
  New:
  `[WARNING:HighCPUUsage] (namespace=billing, pod=api-7d9-2xfgs)`.
  Severity now leads the title instead of the AM state — SRE eyes
  scan severity first at 3am. Resolved alerts render as
  `[✓ RESOLVED:HighCPUUsage]`. Mixed-severity groups fall back to
  `[ALERT:HighCPUUsage]`. Firing count appears in parens after the
  bracket only when greater than 1 (single-alert groups are the
  common case and `(1 firing)` is noise).
- **Remove is now refcount-aware.** `/alertmanager remove <name>`
  deletes the receiver entry, then deletes the underlying webhook
  only if no other receiver still references it. Group webhook
  survives partial removal; fully orphaned webhooks get cleaned up.
- **Rotate rotates the SHARED webhook.** `/alertmanager rotate
  <grouped-receiver>` rotates the webhook used by every receiver in
  that group. Response message lists every affected receiver and
  (for multi-receiver groups) DMs the merged YAML bundle, same
  shape as `/alertmanager rotate all --overdue`. Legacy receivers
  (pre-v1.0.3, empty `GroupName`) keep per-receiver rotation
  semantics for backwards compatibility.
- **Reconciler dedups webhook probes.** Orphan-detection cycles
  call `GetIncomingWebhook` once per unique webhookID instead of
  once per receiver. Reduces API call rate from N (receivers) to
  K (distinct webhooks), where K ≤ N.
- `parseAlertConfigs` validation relaxed: receivers may share a
  `WebhookID` provided they also share `Team + Channel + GroupName`.
  Mismatched ownership (different groups claiming the same hookID)
  remains a hard reject.

### Migration

Existing v1.0.0–v1.0.2 receivers stay on per-receiver webhooks —
no automatic consolidation. Mixed model: an upgraded install runs
old per-receiver and new shared-webhook channels side by side
without alert-delivery interruption. To migrate one channel:

```
/alertmanager remove all --force
/alertmanager add <team> <channel> <am-url> <target>
```

Paste the new YAML into `alertmanager.yml`, reload AM.

## [1.0.2] - 2026-06-11

Route-simulation and admin-form release. Closes the "validate, don't
just generate" reviewer wedge — operators can now confirm a Prometheus
rule's labels actually route to the expected receiver before they cost
an incident.

### Added

- `/alertmanager validate --simulate <labels>` walks Alertmanager's
  loaded route tree against a supplied label set and reports which
  receiver(s) an alert with those labels would dispatch to. Mirrors
  `amtool config routes test`. Read-only — no synthetic alert fired,
  safe to run repeatedly. Uses
  `prometheus/alertmanager/dispatch.NewRoute` directly so the
  simulation matches AM's runtime behavior exactly.
- Bare `/alertmanager validate --simulate` (no labels) prints a
  preset list of runbook-slug starter expressions — one
  copy-pasteable `--simulate runbook=<slug>` per shipped runbook —
  for discoverability.
- Route tester form on the `/admin/inventory` page. Three modes:
  - **Simulate** — read-only route walk against the AM's loaded config
  - **Webhook test** — POST a hardcoded test payload directly to each
    target receiver's webhook (tests Mattermost side only)
  - **End-to-end** — fire a synthetic alert through AM, AM templates
    and delivers via real `slack_configs` (tests the full chain)
- Cascading dropdowns on the route tester form: Mode → Type →
  Target → Channel → Severity. Type dropdown filters Target options
  (group names vs. individual runbook slugs); Channel dropdown
  filters to channels that actually host at least one matching
  receiver. Computed server-side, applied via client-side JS at page
  load and on dropdown change.
- `/alertmanager list` now shows a Rotated column with human age
  (`today`, `yesterday`, `N days ago`, `never`). Overdue receivers
  (opted-in via `on`, past the global threshold) get a `⚠️` prefix.
- Severity-driven attachment sidebar color in alert posts: warning
  yellow, critical red, info blue, resolved green.

### Changed

- `samples/prometheus-rules.yaml` rewritten so all 20 alert rules
  emit the labels each runbook's "Required Prometheus labels"
  footer expects. Compute rules switched from node-level to
  container-level metrics for `namespace` and `pod` coverage.
  Application rules add `namespace` alongside `service` / `app`.
  Persistent-volume rule joins `kubelet_volume_stats_*` with
  `kube_pod_spec_volumes_persistentvolumeclaims_info` to surface
  `pod`. Inline comments document where a metric doesn't carry a
  label natively (relabel hints for `blackbox_exporter`,
  `metric_relabel_configs` for app metrics, kube-state-metrics joins
  for deployment app labels).
- `README.md` rewritten to lead with the runbook-at-fire-time worked
  example. Two-minute setup pushed down a section; the headline is
  the daily-use value, not the YAML plumbing.
- `plugin.json` description rewritten to match the new README
  positioning.
- `CONTRIBUTING.md` adds an "Adding a new runbook" walkthrough that
  references `runbooks/TEMPLATE.md` and documents the
  WHERE / WHAT / READ convention every Quick diagnostics block
  must follow.

### Fixed

- Inverse drift detection on the inventory page (added in 1.0.1)
  surfaces correctly when AM has a receiver that the plugin doesn't
  track. Receiver-list extraction now correctly skips route entries
  and `slack_configs` sub-blocks during regex parse.

## [1.0.1] - 2026-06-11

Reviewer-feedback release. Five distinct asks closed plus several
bug fixes uncovered during smoke testing.

### Added

- **Webhook rotation reminders.** New `WebhookRotationDays` System
  Console setting (default `0` = off). When set, the background
  reconciler DMs sysadmins when an opted-in receiver hasn't been
  rotated within the threshold. Per-receiver opt-in via trailing
  `on` arg to `/alertmanager add`. 7-day repeat cadence per
  receiver. No auto-rotation by design — Alertmanager has no write
  API, so the plugin reminds but never applies. See
  [`docs/ROTATION.md`](docs/ROTATION.md) for the playbook.
- `/alertmanager rotate all --overdue` rotates only receivers past
  the threshold in the calling channel, DMs the merged updated YAML
  as one paste-ready bundle.
- **Inverse drift section** on `/admin/inventory`. Receivers loaded
  in AM that have no matching plugin entry surface as their own
  orange "AM-only receivers" section. Catches hand-edits of
  `alertmanager.yml` plus post-rotation gaps where AM YAML wasn't
  updated.
- **Schema validation in `export --diff-against-loaded`.** Merged
  YAML runs through `prometheus/alertmanager/config.Load` — the
  same parser Alertmanager uses at reload time. Surfaces
  undefined-receiver references, malformed matchers, and route tree
  errors before the operator pastes.
- **Required Prometheus labels** section in 15 of the 20 shipped
  runbooks. Each runbook now documents the labels it expects on
  incoming alerts so the inline diagnostics block has valid
  placeholders to substitute. The 5 runbooks that don't use
  placeholder substitution are skipped.
- `runbooks/TEMPLATE.md` documents the Required Labels convention
  for new contributors.
- WHERE / WHAT / READ rewrite of every Quick diagnostics section
  across all 19 runbooks that have one. Each fenced code block
  carries:
  - **WHERE** — exact tool and context (`shell with kubectl context
    set`, `Grafana → Explore (Prometheus data source)`, `psql to
    primary`, etc.)
  - **WHAT** — command effect plus surrounding theory
  - **READ** — concrete value interpretation and next action

### Security

- **Redacted other-channels' secrets** in
  `export --diff-against-loaded` output. `api_url`, `password`,
  `service_key`, `routing_key`, `integration_url`, `auth_token`,
  `bearer_token`, `webhook_url`, `url`, and `secret` values in
  CONTEXT lines from receivers not owned by the calling channel
  are masked. Own-channel additions (the operator needs them to
  paste) stay un-redacted. Addition lines (plus-sign prefix) are
  never redacted regardless of channel ownership.
- Validation runs on the un-redacted in-memory merge so YAML
  validation stays reliable even when the displayed diff is
  redacted.

### Changed

- Reconciler cycle now runs orphan pruning AND rotation reminder
  check in the same scheduled job. One leader-elected goroutine
  handles both — no second background goroutine introduced.

## [1.0.0] - 2026-06-10

Initial release. Bridges Prometheus Alertmanager to Mattermost via
native incoming webhooks, with 20 canonical SRE runbook receivers
spanning compute, application, database, storage, networking, and
observability categories.

### Added

- Slash commands (all alphabetized, all channel-scoped where it
  makes sense):
  - `/alertmanager add <team> <channel> <am-url> [set]` — bulk-create
    receivers for a named runbook set (`all`, `application`,
    `compute`, `database`, `networking`, `observability`, `storage`)
  - `/alertmanager remove <name|set|all> [--force]` — delete a
    receiver, a runbook set, or every receiver in the channel
  - `/alertmanager rotate <name>` — delete + recreate the webhook
    with a new hook-id
  - `/alertmanager reconcile` — manual orphan prune (also runs
    automatically every 5 minutes)
  - `/alertmanager list` — receivers bound to the current channel
  - `/alertmanager config <name>` — detail card + slack_configs YAML
  - `/alertmanager export` — DM the assembled receivers.yml +
    routes.yml for the channel
  - `/alertmanager validate [name|set] [--webhook-test] [--end-to-end]` —
    pipeline diagnostics (AM reach, receiver-loaded-in-AM check,
    optional webhook test post, optional synthetic alert delivery)
  - `/alertmanager alerts` / `silences` / `status` — Alertmanager
    API queries, output grouped by Alertmanager URL (one section
    per backend, not per receiver)
  - `/alertmanager expire_silence <name> <silence-id>`
  - `/alertmanager docs [topic]` — embedded documentation
  - `/alertmanager about` — version, settings, receiver counts,
    reconciler health, jump-off links
  - `/alertmanager help`

- HTTP endpoints (sysadmin-only, served from the plugin's ServeHTTP):
  - `/admin/inventory` — sortable cross-channel inventory page with
    AM reachability + per-receiver loaded-in-AM badges, search,
    group-by-channel / group-by-team, CSV export
  - `/metrics` — Prometheus-format scrape endpoint, bearer-token
    auth (404 when token unset)

- Background reconciler that prunes receivers whose Mattermost
  webhook was deleted out-of-band. Uses `pluginapi/cluster.Schedule`
  for leader election across HA Mattermost pods — only one pod
  reconciles at a time. Mints + revokes a short-lived sysadmin PAT
  per cycle since plugin RPC doesn't expose webhook CRUD.

- Channel-suffix receiver naming (`<slug>--<channel>`) so the same
  runbook can fan out to multiple channels without collisions.

- Multi-cluster support via per-receiver `WebhookHostOverride`
  (`/alertmanager add --webhook-host=<url>`) — one Mattermost
  serving multiple Alertmanagers reachable via different network
  paths.

- Self-signed Alertmanager certificate support via
  `AlertManagerCABundle` System Console setting.

- Auto-delete janitor for DM'd YAML attachments — `AssembledYAMLTTLHours`
  setting controls retention (0 = disabled).

- Embedded runbooks rendered to static HTML at bundle time
  (`build/render-docs`).

- `samples/prometheus-rules.yaml` — alert rules covering all 20
  runbooks; emits the `runbook: <slug>` label that the plugin's
  routes block matches on.

- Sysadmin and channel-team-admin permission tiers (no
  custom-role machinery).

- Audit logging for privileged operations (add, remove, rotate,
  validate).

### Security

- Webhook URLs and basic-auth credentials never echoed in chat
  output. The detail-card view shows username but masks password.
- Metrics endpoint disabled by default; enabling requires setting
  a token.
- Channel-scoping enforced across all slash commands — a user in
  `#web-alerts` cannot enumerate or retrieve receiver YAML for
  `#db-alerts` via slash command.

[Unreleased]: https://github.com/mattermost/mattermost-plugin-alertmanager/compare/v1.0.3...HEAD
[1.0.3]: https://github.com/mattermost/mattermost-plugin-alertmanager/compare/v1.0.2...v1.0.3
[1.0.2]: https://github.com/mattermost/mattermost-plugin-alertmanager/compare/v1.0.1...v1.0.2
[1.0.1]: https://github.com/mattermost/mattermost-plugin-alertmanager/compare/v1.0.0...v1.0.1
[1.0.0]: https://github.com/mattermost/mattermost-plugin-alertmanager/releases/tag/v1.0.0
