package secscan

// AdviceFor returns remediation for a finding rule.
func AdviceFor(rule string) (Advice, bool) {
	a, ok := advice[rule]
	if ok {
		a.Rule = rule
	}
	return a, ok
}

var actuatorFix = Advice{
	Risk: "An open management endpoint can expose application settings, request paths or internal service names.",
	Fix:  "Expose only the Actuator endpoints you need. Use a separate management port with no Service pointing to it. If operators need another endpoint, require an operator role with Spring Security EndpointRequest.",
	Sample: `management.endpoints.web.exposure.include=health
management.server.port=9091

# In Spring Security, apply this rule before general request rules.
# http.authorizeHttpRequests(auth -> auth
#     .requestMatchers(EndpointRequest.toAnyEndpoint()).hasRole("OPS")
#     .anyRequest().authenticated());`,
	Verify: "Remove the management port from every Service. Scan again. Rotate the credentials named in the finding if the endpoint could reveal them.",
}

// withRisk is the same fix for an endpoint with a risk of its own.
func withRisk(a Advice, risk string) Advice {
	a.Risk = risk
	return a
}

// blockPath is the fix for an endpoint answered by something other than Actuator. "<public path>"
// is filled in with the path of the finding where it is shown.
func blockPath(risk, fix string) Advice {
	return Advice{
		Risk: risk,
		Fix:  fix + " If you use Ingress NGINX and snippets are enabled, block the path at the edge as well.",
		Sample: `metadata:
  annotations:
    nginx.ingress.kubernetes.io/server-snippet: |
      location ^~ <public path> { return 404; }`,
		Verify: "Check the public path and every other route to the Service. Scan again to check access from the cluster.",
	}
}

var advice = map[string]Advice{
	"actuator-index": withRisk(actuatorFix, "Spring Boot Actuator is the management interface of the application, and its menu opened without a login. "+
		"The menu lists what else can be read or done, such as settings, logs or a memory dump. Check the other findings of this workload."),
	"actuator-env": withRisk(actuatorFix, "Anyone who can reach this path reads the configuration of the application: database addresses, user names, internal services and, "+
		"unless values are masked, passwords and tokens. Treat every credential the workload uses as known to others and rotate it."),
	"actuator-configprops": withRisk(actuatorFix, "Anyone who can reach this path reads the settings of every component of the application, with passwords and tokens unless values are masked. Rotate the credentials the workload uses."),
	"actuator-mappings": withRisk(actuatorFix, "This lists every web path the application answers, with the code that handles each one, including admin and internal paths. "+
		"Someone who reads it knows which requests to try."),
	"actuator-gateway-routes": withRisk(actuatorFix, "This path lists every route of the gateway, which is a map of the internal services. Where it also accepts writes, an attacker can add routes, "+
		"and versions of Spring Cloud Gateway without the fix for CVE-2022-22947 then run the attacker's code. Update the gateway and close the endpoint."),
	"actuator-heapdump": {
		Risk:   "A heap dump is a copy of everything in the memory of the application: passwords, tokens, session data and personal data. Whoever downloads it has all of them. Making one can also stall the application.",
		Fix:    "Keep heapdump out of the web exposure list. Put any remaining management endpoints on a separate port with no Service pointing to it.",
		Sample: "management.endpoints.web.exposure.include=health\nmanagement.endpoints.web.exposure.exclude=heapdump\nmanagement.server.port=9091",
		Verify: "Confirm the heapdump link is gone from the Actuator index. Rotate the credentials in the finding if a dump could have been taken.",
	},
	"actuator-threaddump": {
		Risk:   "Thread dumps reveal running code and other application details.",
		Fix:    "Remove threaddump from the web exposure list.",
		Sample: "management.endpoints.web.exposure.exclude=threaddump",
		Verify: "Check that the Actuator index no longer lists threaddump.",
	},
	"actuator-logfile": {
		Risk:   "Application logs can contain credentials, requests and personal data.",
		Fix:    "Remove logfile from the web exposure list. Give operators logs through their normal access controls.",
		Sample: "management.endpoints.web.exposure.exclude=logfile",
		Verify: "Check that the Actuator index no longer lists logfile. Rotate credentials that may have appeared in logs.",
	},
	"actuator-shutdown": {
		Risk:   "An open shutdown endpoint can take the application offline.",
		Fix:    "Disable the shutdown endpoint and exclude it from web exposure.",
		Sample: "management.endpoint.shutdown.enabled=false\nmanagement.endpoints.web.exposure.exclude=shutdown",
		Verify: "Check that the Actuator index no longer lists shutdown.",
	},
	"actuator-restart": {
		Risk:   "An open restart endpoint can interrupt the application.",
		Fix:    "Disable the restart endpoint and exclude it from web exposure.",
		Sample: "management.endpoint.restart.enabled=false\nmanagement.endpoints.web.exposure.exclude=restart",
		Verify: "Check that the Actuator index no longer lists restart.",
	},
	"actuator-refresh": {
		Risk:   "An open refresh endpoint can trigger changes to live application settings.",
		Fix:    "Remove refresh from the web exposure list.",
		Sample: "management.endpoints.web.exposure.exclude=refresh",
		Verify: "Check that the Actuator index no longer lists refresh.",
	},
	"openapi": blockPath(
		"This is the machine-readable description of the whole API: every path, its parameters and data models, including admin and internal calls. It was served without a login. Someone who reads it knows exactly which requests to try, and finds any call that forgot to check who is asking.",
		"Turn the API description off in production (Springdoc: springdoc.api-docs.enabled=false) or require a login for it."),
	"swagger": blockPath(
		"This is Swagger UI, a web page that lists every call of the API and can send them with one click. It opened without a login, so anyone who reaches it can browse the API and try the calls, including ones that change data if those do not check the caller.",
		"Turn Swagger UI off in production (Springdoc: springdoc.swagger-ui.enabled=false) or require a login for it."),
	"pprof": blockPath(
		"This is the Go profiler. Without a login, anyone can dump the memory and running goroutines of the process, which can contain tokens and request data, and can start CPU profiles that slow the application down.",
		"Do not register net/http/pprof on the serving port. Serve it on localhost or a port no Service points to."),
	"metrics": blockPath(
		"This is the Prometheus metrics page. It shows request paths, error counts, versions and often the names of databases and internal services. It does not let anyone change anything, but it gives a map of the application to whoever reads it.",
		"Serve metrics on a separate port that only Prometheus can reach, or block the path from outside."),
	"jolokia": blockPath(
		"Jolokia turns Java management (JMX) into web requests. Without a login, a caller can read the configuration and memory of the application, and in common setups call management operations that lead to running code on it.",
		"Remove Jolokia from the web application, or require a login and allow only the read operations you need."),
	"rabbitmq-console": blockPath(
		"This is the management interface of RabbitMQ, answering without a login or with a default one. It shows queues, users and connections, and can read or delete messages.",
		"Require a strong login, remove the default guest account and do not publish the management port."),
	"h2-console": blockPath(
		"This is the web console of the H2 database. It can run any SQL, and through H2 functions it can run code on the server.",
		"Set spring.h2.console.enabled=false in every deployed environment."),
	"git-head": {
		Risk:   "The .git folder of the source code is served by the web server. Its files can usually be downloaded one by one and rebuilt into the source code and its history, including passwords that were committed once.",
		Fix:    "Build the web image with an explicit list of files. Exclude the repository metadata from the build context.",
		Sample: "# .dockerignore\n.git",
		Verify: "Check the final image and scan again. Review whether any repository files were exposed.",
	},
	"dotenv": {
		Risk:   "A .env file is served by the web server. These files normally hold database passwords and API keys in plain text, so treat them as known to others.",
		Fix:    "Exclude environment files from the web image and document root. Supply runtime credentials through Secrets.",
		Sample: "# .dockerignore\n.env\n.env.*",
		Verify: "Check the final image and scan again. Rotate credentials that may have been exposed.",
	},
	"privileged": {
		Risk:   "A privileged container can access host resources and bypass container restrictions.",
		Fix:    "Remove privileged mode. Grant only the individual permissions the container needs.",
		Sample: "securityContext:\n  privileged: false\n  capabilities:\n    drop: [ALL]",
		Verify: "Roll out the workload and check the new pods start with privileged mode disabled.",
	},
	"host-network": {
		Risk:   "Sharing the node network gives a pod direct access to node interfaces and ports.",
		Fix:    "Use pod networking. Publish application ports through a Service.",
		Sample: "spec:\n  hostNetwork: false",
		Verify: "Check the new pods use pod networking.",
	},
	"host-pid": {
		Risk:   "The container can see processes on the node and may be able to affect them.",
		Fix:    "Keep the workload in its own process namespace.",
		Sample: "spec:\n  hostPID: false",
		Verify: "Check hostPID on the new pods.",
	},
	"host-ipc": {
		Risk:   "The container can see or interact with interprocess communication on the node.",
		Fix:    "Use the pod's own IPC namespace.",
		Sample: "spec:\n  hostIPC: false",
		Verify: "Check hostIPC on the new pods.",
	},
	"host-path": {
		Risk:   "A hostPath mount gives the workload access to files on the node.",
		Fix:    "Use a volume that Kubernetes manages. Use an emptyDir for temporary files or a PersistentVolumeClaim for data that must survive a pod replacement.",
		Sample: "volumes:\n  - name: scratch\n    emptyDir: {}",
		Verify: "Roll out the workload and check its pods have no hostPath volumes.",
	},
	"dangerous-capability": {
		Risk:   "Powerful Linux capabilities can widen what a compromised process can do.",
		Fix:    "Drop all capabilities. Add back only those the application needs.",
		Sample: "securityContext:\n  capabilities:\n    drop: [ALL]",
		Verify: "Check the new container's security context and confirm the application works.",
	},
	"run-as-root": {
		Risk:   "Running as root gives a compromised process more control inside the container.",
		Fix:    "Use an image that supports a non-root user and require it in the workload.",
		Sample: "securityContext:\n  runAsNonRoot: true\n  runAsUser: 10001",
		Verify: "Roll out the workload and check that the new container runs with the expected user ID.",
	},
	"privilege-escalation": {
		Risk:   "A process can gain privileges from its executable when privilege escalation is allowed.",
		Fix:    "Disable privilege escalation and remove privileged mode.",
		Sample: "securityContext:\n  privileged: false\n  allowPrivilegeEscalation: false",
		Verify: "Check the effective security context after rollout.",
	},
	"strong-account-token": {
		Risk:   "A process that gets the mounted token can make Kubernetes API calls with the account's rights.",
		Fix:    "Disable token mounting if the workload does not need the API. Remove any explicit token projection. Otherwise use an account with only the permissions the workload needs.",
		Sample: "spec:\n  automountServiceAccountToken: false",
		Verify: "Check the new pod volumes and the account's effective permissions.",
	},
	"cluster-admin-binding": {
		Risk:   "The subject has full control within the scope of the binding.",
		Fix:    "Bind the subject to a narrower role. Recreate the binding to change its immutable roleRef.",
		Sample: "roleRef:\n  apiGroup: rbac.authorization.k8s.io\n  kind: ClusterRole\n  name: view",
		Verify: "Review the subject's effective permissions in the affected namespace or cluster.",
	},
	"wildcard-binding": {
		Risk:   "Wildcard permissions can grant access to APIs and actions the subject does not need.",
		Fix:    "List the API groups, resources and verbs the subject needs explicitly.",
		Sample: "rules:\n  - apiGroups: [\"\"]\n    resources: [pods]\n    verbs: [get, list]",
		Verify: "Check the subject can perform required actions and that extra rights are gone.",
	},
	"broad-subject-binding": {
		Risk:   "An anonymous user or any authenticated identity may inherit the binding's permissions.",
		Fix:    "Bind the role to a specific, approved identity instead of a broad built-in group.",
		Sample: "subjects:\n  - kind: ServiceAccount\n    name: shop\n    namespace: shop",
		Verify: "Review bindings for system:anonymous, system:unauthenticated and system:authenticated.",
	},
	"no-network-policy": {
		Risk: "A public workload without network restrictions may be reachable from other pods and may reach more services than it needs.",
		Fix:  "Apply a default deny ingress policy and add allow rules for the workloads and ingress controllers that need access. Confirm the network plugin enforces NetworkPolicy.",
		Sample: `apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: default-deny-ingress
spec:
  podSelector: {}
  policyTypes: [Ingress]
  ingress: []`,
		Verify: "Check that approved callers still work and other callers cannot reach the workload.",
	},
	"hardcoded-credential": {
		Risk: "Credentials in configuration can be read by anyone who can see the workload settings or ConfigMap.",
		Fix:  "Rotate the credential. Store the replacement in a Secret and reference it from the workload.",
		Sample: `env:
  - name: DB_PASSWORD
    valueFrom:
      secretKeyRef:
        name: shop-database
        key: password`,
		Verify: "Check that the workload reads the Secret and that the old credential is gone from configuration.",
	},
	"image-vulnerabilities": {
		Risk:   "Known vulnerabilities may let someone compromise an application or its dependencies.",
		Fix:    "Update the affected packages or replace the base image. Rebuild and pin the rebuilt image by digest.",
		Sample: "image: shop@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Verify: "Roll out the rebuilt image and check a fresh scanner report for its digest.",
	},
	"image-unpinned": {
		Risk:   "A registry can serve different image content under the same tag.",
		Fix:    "Reference the reviewed image with its registry digest.",
		Sample: "image: shop@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Verify: "Check that the workload specifies a digest and that the running image matches it.",
	},
	"image-mutable-tag": {
		Risk:   "The latest tag may resolve to a different image each time a pod starts.",
		Fix:    "Reference the reviewed image with its registry digest.",
		Sample: "image: shop@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Verify: "Check that a new pod uses the intended digest.",
	},
	"image-age": {
		Risk:   "An older build may contain dependencies that missed security updates.",
		Fix:    "Rebuild from a maintained base image and pin the rebuilt image by digest.",
		Sample: "image: shop@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Verify: "Check the build date and vulnerability report for the new image.",
	},
}
