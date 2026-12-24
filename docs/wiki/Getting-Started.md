# Getting Started

> Try k9w on your machine, with Docker, or install it in a cluster.

**On this page:** [1. Try it on your machine (no login)](#1-try-it-on-your-machine-no-login) · [2. Docker, with accounts and two-factor](#2-docker-with-accounts-and-two-factor) · [3. Quickest in-cluster install](#3-quickest-in-cluster-install) · [First steps in the app](#first-steps-in-the-app) · [Next](#next)

k9w can be run locally against your kubeconfig, in Docker with local accounts and two-factor authentication, or in-cluster via Helm. Three startup modes cover these setups; for full Helm, Ingress and Gateway API setup see [Installation](Installation) and [Configuration](Configuration), and for navigation shortcuts see [Keybindings](Keybindings).

| Mode | How it starts | Login | Use it for |
|---|---|---|---|
| Dev | `serve --dev-kubeconfig` | None | A quick look at your own cluster |
| Local | `serve --kubeconfig ... --users-file ... --external-url ...` | Password + second factor | Trying accounts and roles on your machine |
| In-cluster | Helm chart | Password + second factor | A shared deployment |

## 1. Try it on your machine (no login)

Needs Go 1.27+, Node 22+ and a working kubeconfig.

```sh
git clone https://github.com/QuanBlue/k9w
cd k9w
make build
./bin/k9w serve --dev-kubeconfig
```

Open `http://127.0.0.1:8080`. Add `--feature-exec` for the shell or `--read-only=false` for writes.

> [!CAUTION]
> Dev mode has no login and listens on `127.0.0.1` only. Anyone who can reach the port acts as you. Never expose it.

## 2. Docker, with accounts and two-factor

For trying the sign-in flow on your own machine (Linux; use Chrome or Firefox).

```sh
mkdir -p ~/.config/k9w

# Create the first account. This prints a one-time link.
docker run --rm -it --user "$(id -u):$(id -g)" -v "$HOME/.config/k9w:/data" \
  ghcr.io/quanblue/k9w:0.19.4 \
  user add admin --group k9w:super-admin --users-file /data/users.json --url http://localhost:8080

# Start the server, then open the link.
docker run --rm --network host --user "$(id -u):$(id -g)" \
  -v "$HOME/.config/k9w:/data" -v "$HOME/.kube/config:/kube/config:ro" \
  ghcr.io/quanblue/k9w:0.19.4 \
  serve --kubeconfig /kube/config --users-file /data/users.json --external-url http://localhost:8080
```

- Your kubeconfig must be allowed to impersonate users (a cluster-admin one is) and must not rely on certificate files or `exec` plugins outside the container.
- Port 8080 taken? Add `--listen 127.0.0.1:<port>` to `serve` and use the same port in `--url` and `--external-url`.
- Docker Desktop (macOS, Windows) has no `--network host`: publish with `-p 8080:8080`, add `--listen 0.0.0.0:8080`, and use a kubeconfig whose server is not `127.0.0.1`.

The cluster also needs bindings for the k9w groups. See [local mode](https://github.com/QuanBlue/k9w/blob/master/docs/local-mode.md#rbac-the-kubeconfig-identity-needs).

<p align="center">
<img src="images/login.png" alt="k9w sign-in screen" width="800"><br>
<em>Sign-in: password first, then the second factor.</em>
</p>

## 3. Quickest in-cluster install

Needs Kubernetes 1.28+ and `kubectl` and `helm`.

With TLS through an Ingress:

```sh
helm install k9w oci://ghcr.io/quanblue/charts/k9w --version 0.19.4 \
  -n k9w --create-namespace \
  --set ingress.enabled=true --set ingress.host=k9w.example.com \
  --set ingress.className=<class> --set ingress.tls.secretName=k9w-tls
```

To share a domain, add `--set ingress.path=/k9w` to serve k9w at `https://<host>/k9w` (forward the path unchanged; no rewrite or strip-prefix rule).

No Ingress yet? For a quick trial:

```sh
helm install k9w oci://ghcr.io/quanblue/charts/k9w --version 0.19.4 \
  -n k9w --create-namespace --set externalURL=http://localhost:8080
kubectl -n k9w port-forward svc/k9w 8080:80
```

> [!IMPORTANT]
> k9w only answers for the host in `externalURL`, so open exactly `http://localhost:8080`.

Create the first account. It prints a one-time link where you set a password and a second factor:

```sh
kubectl -n k9w exec deploy/k9w -- k9w user add alice --group k9w:super-admin
```

## First steps in the app

| Key | Action |
|---|---|
| <kbd>j</kbd> <kbd>k</kbd> | Move down / up |
| <kbd>Enter</kbd> / <kbd>Esc</kbd> | Drill down / go back |
| <kbd>/</kbd> | Filter |
| `:pods`, `:deploy`, `:ns`, `:ctx` | Command bar |
| <kbd>?</kbd> | Keys of the current view |
| `:guide` | The user guide |

<table>
<tr>
<td width="50%" align="center" valign="top">
<img src="images/pods-dark.png" alt="Pods view in the k9s dark theme"><br>
<em>Pods, default k9s dark theme</em>
</td>
<td width="50%" align="center" valign="top">
<img src="images/pods-light.png" alt="Pods view in a light theme"><br>
<em>The same view in a light theme (<code>:theme</code>)</em>
</td>
</tr>
</table>

## Next

- [Installation](Installation) for TLS, upgrades and uninstall
- [Users, Roles and Access](Users-Roles-and-Access)
- [Configuration](Configuration) to turn features on

---

<div align="center">

[← Comparison](Comparison) &nbsp;|&nbsp; [Installation →](Installation)

</div>
