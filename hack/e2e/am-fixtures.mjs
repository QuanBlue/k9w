// Manifests of the alertmanager e2e mode (local-alertmanager.spec.mjs): small Prometheus, vmalert and
// VictoriaMetrics servers in the namespace k9w-e2e-am of the kind cluster. The images are pinned and run.sh
// loads them into the node first (am_images). Nothing here needs the internet at run time.
//
//   prom-push      Prometheus that sends its alerts to k9w (alerting.alertmanagers, bearer token file)
//   prom-bad      the same with a wrong token (k9w answers 401, nothing arrives)
//   prom-pull      Prometheus without an alertmanager: k9w reads its /api/v1/alerts (the pull)
//   vmalert        vmalert reading prom-push, sending to k9w (-notifier.url, -notifier.bearerTokenFile)
//   vm-single      VictoriaMetrics single with -vmalert.proxyURL (the /api/v1/alerts fallback of the pull)
//   vmalert-pull   the vmalert behind vm-single, with no notifier
//
// k9w runs on the host here: the Service k9w-host points at the docker network gateway, where the
// receiver listens.
export const AM_NS = "k9w-e2e-am";
export const IMG = {
  prometheus: "docker.io/prom/prometheus:v3.5.0",
  vmalert: "docker.io/victoriametrics/vmalert:v1.131.0",
  vmsingle: "docker.io/victoriametrics/victoria-metrics:v1.131.0",
  grafana: "docker.io/grafana/grafana:12.1.0",
  karma: "ghcr.io/prymitive/karma:v0.121",
};

const rule = (name, expr, labels = {}, annotations = {}) => ({ name, expr, labels, annotations });

/** The alert rules of each server, as {name, expr, labels, annotations}. */
export function rules(stopAt) {
  const sev = { severity: "warning" };
  const ns = (n) => ({ ...sev, namespace: n });
  return {
    push: [
      rule("E2EAlwaysFiring", "vector(1)", ns("k9w-e2e"), { summary: "always firing, sent by Prometheus" }),
      // Fires until stopAt (epoch seconds), then Prometheus sends it resolved.
      rule("E2EFiresThenStops", `vector(1) and on() (vector(time()) < ${stopAt})`, ns("k9w-e2e"), { summary: "fires, then stops" }),
      rule("E2EOtherNamespace", "vector(1)", ns("k9w-e2e-am"), { summary: "another namespace, for the permission checks" }),
    ],
    bad: [rule("E2EBadToken", "vector(1)", ns("k9w-e2e"))],
    pull: [rule("E2EPulled", "vector(1)", ns("k9w-e2e"), { summary: "read by k9w from /api/v1/alerts" })],
    vmalert: [
      rule("E2EVmalertFiring", "vector(1)", ns("k9w-e2e"), { summary: "sent by vmalert" }),
      rule("E2EVmalertStops", `vector(1) and on() (vector(time()) < ${stopAt})`, ns("k9w-e2e"), { summary: "vmalert, then stops" }),
    ],
    vmpull: [rule("E2EVmPulled", "vector(1)", ns("k9w-e2e"), { summary: "read through vm-single and its vmalert proxy" })],
  };
}

const yamlRules = (list) =>
  JSON.stringify({
    groups: [{ name: "e2e", interval: "5s", rules: list.map((r) => ({ alert: r.name, expr: r.expr, for: "0s", labels: r.labels, annotations: r.annotations })) }],
  });

const cm = (name, data) => ({ apiVersion: "v1", kind: "ConfigMap", metadata: { name, namespace: AM_NS }, data });
const svc = (name, port) => ({ apiVersion: "v1", kind: "Service", metadata: { name, namespace: AM_NS }, spec: { selector: { app: name }, ports: [{ port, targetPort: port }] } });
const deploy = (name, container, volumes) => ({
  apiVersion: "apps/v1",
  kind: "Deployment",
  metadata: { name, namespace: AM_NS },
  spec: {
    replicas: 1,
    selector: { matchLabels: { app: name } },
    template: { metadata: { labels: { app: name } }, spec: { containers: [{ name, imagePullPolicy: "IfNotPresent", ...container }], volumes } },
  },
});
const configVolume = (cmName, name = cmName.endsWith("-rules") ? "rules" : "config") => ({ name, configMap: { name: cmName } });
const secretVolume = (name, secret) => ({ name, secret: { secretName: secret } });

function prometheus(name, ruleList, token) {
  const alerting = token
    ? {
        alerting: {
          alertmanagers: [
            {
              scheme: "http",
              path_prefix: "/alertmanager/default",
              authorization: { type: "Bearer", credentials_file: "/etc/prometheus/secrets/token/token" },
              static_configs: [{ targets: ["k9w-host:9094"] }],
            },
          ],
        },
      }
    : {};
  const cfg = JSON.stringify({ global: { scrape_interval: "5s", evaluation_interval: "5s" }, rule_files: ["/etc/prometheus/rules/rules.yml"], ...alerting });
  return [
    cm(`${name}-config`, { "prometheus.yml": cfg, "rules.yml": yamlRules(ruleList) }),
    deploy(
      name,
      {
        image: IMG.prometheus,
        args: ["--config.file=/etc/prometheus/prometheus.yml", "--storage.tsdb.path=/prometheus", "--rules.alert.resend-delay=10s", "--web.enable-lifecycle"],
        ports: [{ containerPort: 9090 }],
        readinessProbe: { httpGet: { path: "/-/ready", port: 9090 }, periodSeconds: 2 },
        volumeMounts: [
          // The rules sit next to the config file: one ConfigMap, two keys.
          { name: "config", mountPath: "/etc/prometheus/prometheus.yml", subPath: "prometheus.yml" },
          { name: "config", mountPath: "/etc/prometheus/rules/rules.yml", subPath: "rules.yml" },
          ...(token ? [{ name: "token", mountPath: "/etc/prometheus/secrets/token" }] : []),
          { name: "data", mountPath: "/prometheus" },
        ],
      },
      [configVolume(`${name}-config`), { name: "data", emptyDir: {} }, ...(token ? [secretVolume("token", token)] : [])],
    ),
    svc(name, 9090),
  ];
}

function vmalert(name, ruleList, { datasource, notifier, token }) {
  return [
    cm(`${name}-rules`, { "rules.yml": yamlRules(ruleList) }),
    deploy(
      name,
      {
        image: IMG.vmalert,
        args: [
          "-rule=/rules/rules.yml",
          `-datasource.url=${datasource}`,
          "-evaluationInterval=5s",
          "-rule.resendDelay=10s",
          `-external.url=http://${name}:8880`,
          ...(notifier ? [`-notifier.url=${notifier}`, "-notifier.bearerTokenFile=/secrets/token/token"] : ["-notifier.blackhole"]),
        ],
        ports: [{ containerPort: 8880 }],
        readinessProbe: { httpGet: { path: "/health", port: 8880 }, periodSeconds: 2 },
        volumeMounts: [{ name: "rules", mountPath: "/rules" }, ...(token ? [{ name: "token", mountPath: "/secrets/token" }] : [])],
      },
      [configVolume(`${name}-rules`), ...(token ? [secretVolume("token", token)] : [])],
    ),
    svc(name, 8880),
  ];
}

/** Objects for kubectl apply. The runner creates the namespace and the spec creates the Secrets. */
export function manifests({ hostIP, port, stopAt, goodSecret = "k9w-alerts-token", badSecret = "k9w-alerts-bad" }) {
  const r = rules(stopAt);
  const items = [
    // The receiver of k9w on the host: a Service without a selector and the gateway's address.
    { apiVersion: "v1", kind: "Service", metadata: { name: "k9w-host", namespace: AM_NS }, spec: { ports: [{ port: 9094, targetPort: port }] } },
    { apiVersion: "v1", kind: "Endpoints", metadata: { name: "k9w-host", namespace: AM_NS }, subsets: [{ addresses: [{ ip: hostIP }], ports: [{ port }] }] },
    ...prometheus("prom-push", r.push, goodSecret),
    ...prometheus("prom-bad", r.bad, badSecret),
    ...prometheus("prom-pull", r.pull, null),
    ...vmalert("vmalert", r.vmalert, { datasource: "http://prom-push:9090", notifier: "http://k9w-host:9094/alertmanager/default", token: goodSecret }),
    ...vmalert("vmalert-pull", r.vmpull, { datasource: "http://vm-single:8428" }),
    deploy("vm-single", {
      image: IMG.vmsingle,
      args: ["-storageDataPath=/data", "-retentionPeriod=1d", "-vmalert.proxyURL=http://vmalert-pull:8880", "-selfScrapeInterval=0"],
      ports: [{ containerPort: 8428 }],
      readinessProbe: { httpGet: { path: "/health", port: 8428 }, periodSeconds: 2 },
      volumeMounts: [{ name: "data", mountPath: "/data" }],
    }, [{ name: "data", emptyDir: {} }]),
    svc("vm-single", 8428),
  ];
  return { apiVersion: "v1", kind: "List", items };
}

export const DEPLOYMENTS = ["prom-push", "prom-bad", "prom-pull", "vmalert", "vmalert-pull", "vm-single"];
