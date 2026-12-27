# Security Check

> Check your own Kubernetes cluster from inside for exposed endpoints, risky container images, unsafe workload settings and overly wide RBAC rights, ordered worst first with evidence and copyable fixes.

**On this page:** [What it checks](#what-it-checks) · [What it does not check](#what-it-does-not-check) · [Turn it on](#turn-it-on) · [Use the view](#use-the-view) · [Keys](#keys) · [Who can read and act](#who-can-read-and-act) · [Alerts and assistant](#alerts-and-assistant)

> [!IMPORTANT]
> k9w **does not test from outside the cluster**, **does not see rules at a proxy outside the cluster**, and **no finding does not mean secure**. Exposure is always derived from cluster configuration ("Public by configuration, not tested from outside"), and anything k9w could not read, understand or probe is listed in the **Not checked** gaps notice.

<img src="images/security-check.webp" alt="Security check with findings ordered worst first (sample data)" width="800"><br>

## What it checks

`:security` groups findings into four areas and orders them worst first:

- **Endpoints:** reads Services, EndpointSlices, Ingresses, HTTPRoutes, workloads and gateway route ConfigMaps/env (such as Spring Cloud Gateway routes) to trace paths from the cluster edge to backend Services (`Via`). Probes ready Service endpoints from inside the cluster with a fixed list of read-only `GET` requests (no body, no credentials, no redirects, 3 s timeout, rate-limited) for common management or sensitive endpoints (Spring Boot Actuator index/`env`/`configprops`/`mappings`/`gateway/routes`, OpenAPI/Swagger, `/.git/HEAD`, `/.env`, Go pprof, Prometheus `/metrics`, Jolokia, common consoles). Dump and control endpoints (`heapdump`, `threaddump`, `logfile`, `shutdown`, `restart`, `refresh`) are never requested; they are reported only when advertised by an actuator index. Response bodies and header values are never stored.
- **Images:** reads Trivy Operator `VulnerabilityReport` objects when present in the cluster, or compact scan results from an optional digest-pinned scanner CronJob (off by default) with CISA KEV and FIRST EPSS feeds. Groups CVEs into one finding per image with affected workloads, package, installed and fixed versions. Without a scanner source, images are reported as **not scanned** in the gaps list (never as "no vulnerabilities") and still checked for mutable tags and missing digests.
- **Settings:** checks workloads for privileged containers, `hostPID`/`hostIPC`/`hostNetwork`, dangerous Linux capabilities, `hostPath` volumes, running as root, privilege escalation allowed, public workloads in namespaces without a `NetworkPolicy`, and credentials written directly in environment variables or ConfigMaps instead of Secrets (reports the key and location, never the value; k9w does not list Secrets).
- **Access:** checks ServiceAccount token mounting on accounts with strong rights, subjects bound to `cluster-admin` or wildcard rules, and anonymous or `system:authenticated` bindings beyond discovery.

## What it does not check

- **External reachability:** k9w never sends requests to public host names or load balancer IPs from outside the cluster.
- **External proxies, firewalls and WAFs:** a path marked **Public by configuration, not tested from outside** may be blocked by a reverse proxy, CDN or firewall in front of the cluster that k9w cannot see.
- **Runtime intrusion or past access:** k9w does not inspect ingress logs or detect whether an exposed endpoint was already called.
- **Unreadable or unsupported parts:** if RBAC, network policies, remote proxy permissions, gateway route expressions or an image scanner are missing or unreadable, k9w lists them in the **Not checked** gaps notice instead of staying silent.

## Turn it on

The security check is **off by default**.

1. As a member of `k9w:super-admin`, open **Admin > Clusters > Edit > General > Security check**.
2. Turn on **Enable security check for this cluster** and save (with two-factor step-up). It applies without a restart.

With Helm, for every cluster:

| Value | Default | Meaning |
|---|---|---|
| `security.enabled` | `false` | Turns `:security` on for every cluster. `true` locks the switch in the console |

## Schedule scans

Open **Admin > Security > Security scans** to choose Off, Daily, Weekly, or Custom cron for all enabled clusters. The deployment default is daily at 02:00 UTC, and Off leaves the **Scan** button available to super-admins. Changes to the default Helm schedule apply live across replicas. A custom value in Helm's `security.schedule` locks the row. See [Security scan schedule](../configuration.md#security-scan-schedule).

## Use the view

- **One row per problem:** the same finding on several objects is one row with its count; click it or press <kbd>Enter</kbd> to show them under the row, as a tree; click again or press <kbd>Esc</kbd> to close. A filter searches every finding.
- **Progress:** while a scan runs, a bar shows its step (workloads and services, settings and rights, endpoints, image reports), the endpoints checked so far, the time taken and how long the last scan took.
- **Header:** shows the state of the last scan (time or error), the next scheduled scan, what was checked, active counts per severity (`CRIT`, `HIGH`, `MED`, `LOW`), and a **Scan** button when you are allowed to trigger an on-demand scan.
- **Export:** choose **Export** next to **Refresh** and select **HTML** or **Word**. The file includes scan coverage, all available findings grouped by problem, accepted risks and resolved findings, regardless of the selected tab or filters. Open the HTML file in a browser to print it or save it as a PDF. The report starts with a cover page holding the scanner version and the summary, and colours each problem by severity: Critical red, High orange, Medium yellow, Low blue. In the HTML file each problem folds, can be sorted by severity, and is linked from the problem index.
- **Include AI analysis:** turn this on in the export menu to add a prioritized action plan and an explanation of up to eight problems, worst first. The assistant uses your profile language and sends stored finding samples to the configured model, subject to your access and the assistant's usage limits. It runs no tools and creates no chat History entries. Review its advice before acting. The progress dialog shows how many problems have been processed. You can run the analysis in the background and reopen it from the progress chip; reloading the page or signing out ends it. Leaving the dialog asks first, and **Stop analysis** ends the export. A finished export names any problems the assistant could not analyze and explains why.
- **Not checked (gaps):** sits directly above the table so missing checks cannot be mistaken for a safe cluster.
- **Tabs:** `All`, `Endpoints`, `Images`, `Settings`, `Access`, `Accepted` and `Resolved` (findings that disappeared in the last 7 days).
- **Table:** sorted worst first (`SEVERITY`, `TITLE`, `OBJECT`, `EXPOSURE`, `FIRST SEEN`), with the normal `/` filter, column sorting and k9s keyboard navigation.
- **Detail panel (`Enter` or `d`):**
  - Risk explanation and evidence lines (all untrusted cluster strings rendered as plain text only).
  - For endpoints: the `Via` chain from edge to Service, inside path and public path.
  - For images: a CVE table with KEV, EPSS, package, installed and fixed versions (valid `CVE-YYYY-NNNN` IDs link to NVD), plus the workloads using the image.
  - Copyable fix sample and verification steps.
  - **Rotate these:** links to Secrets and ConfigMaps the workload mounts or reads, when an open endpoint could have exposed them.
  - Actions: open the object (`o`), edit it with the normal YAML editor (`e`), accept the risk with a reason and duration up to 180 days (`x`), end an acceptance (`x`), or ask the assistant (`a`).

## Keys

| Key | Action |
|---|---|
| <kbd>Enter</kbd> / <kbd>d</kbd> | Open finding details |
| <kbd>o</kbd> | Open the object (Describe) |
| <kbd>e</kbd> | Edit the object in the YAML editor |
| <kbd>s</kbd> | Start a scan now (super-admin, two-factor step-up) |
| <kbd>x</kbd> | Accept risk (up to 180 days) or end acceptance (super-admin, two-factor step-up) |
| <kbd>a</kbd> | Ask the assistant to explain this finding |
| <kbd>[</kbd> / <kbd>]</kbd> | Previous / next tab |
| <kbd>v</kbd> | Cycle severity filter |
| <kbd>/</kbd> | Filter rows |
| <kbd>r</kbd> | Read the report again |
| <kbd>Shift</kbd>+<kbd>E</kbd> | Export the security report as HTML or Word |
| <kbd>Esc</kbd> | Close detail/dialog, clear filter, or go back |

Press <kbd>?</kbd> in the view for all keys.

## Who can read and act

- **`k9w:super-admin`** and the **k9w cluster admins of that cluster** can open `:security` and read findings. Every read is audited.
- **Only `k9w:super-admin`** can switch the feature on or off, trigger an on-demand scan, accept a risk, or end an acceptance (each requires two-factor step-up).
- Other roles (`viewer`, `editor`, namespace `admin`, or cluster admins of other clusters) do not see `:security` in the command bar, toolbar, help or user guide.

## Alerts and assistant

- **Alert rule (`security-finding`):** in **Admin > Clusters > Edit > Alerts**, enable **New critical security finding** to notify your chat channels only when a scan discovers a new critical finding.
- **AI assistant (`a`):** asks the assistant to explain one existing finding by sending only its finding ID to the server; the server loads the finding itself and refuses vulnerability hunting, exploits or privilege escalation.

---

<div align="center">

[← Traffic Map](Traffic-Map) · [Features](Features)

</div>
