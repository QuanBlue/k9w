// The commands of the "?" overlay. Every word the command bar knows is named
// here (helpCommands.test.ts), left out only when the server or the account has
// no use for it.

export interface CommandHelpOpts {
  ai?: boolean;
  portForward?: boolean;
  rightSizing?: boolean;
  trafficMap?: boolean;
  security?: boolean;
  admin?: boolean;
}

type Row = [command: string, description: string, needs?: keyof CommandHelpOpts];

const COMMANDS: Row[] = [
  [":<resource> [ns]", "Open a resource (pods, svc, deploy, crd...)"],
  [":ns [name]", "Namespaces / switch namespace"],
  [":helm [ns]", "Helm releases (also :chart, :charts)"],
  [":pulses [ns|all]", "Dashboard of the cluster's state (also :pulse, :pu)"],
  [":xray <res> [ns]", "Tree of workloads down to containers and what they use (deploy, sts, ds, rs, job, cj, po, svc)"],
  [":rbac [role]", "Rules of a ClusterRole (:rbac <name>) or a Role (:rbac <ns>/<name>); no name lists ClusterRoles"],
  [":can-i [ns]", "What you may do in a namespace (also :cani); --as <user> for administrators"],
  [":can-i <verb> <res>", "Check one action: [name] [-n ns|all] [--as user]"],
  [":<res>.<group>", "Disambiguate (events.events.k8s.io)"],
  [":pf", "Active port forwards (also :portforwards)", "portForward"],
  [":rightsizing [ns|all]", "Requests and limits against real use, with suggestions (also :rsz)", "rightSizing"],
  [":traffic [ns|all]", "Service traffic map of all namespaces or one: callers, callees, failure rates and graph (also :tm)", "trafficMap"],
  [":security", "Security check of this cluster: exposed endpoints, image CVEs, settings and rights", "security"],
  [":alerts", "Alerts of this cluster from every source: filter, details, silence, ask the assistant (also :alert)"],
  [":overview", "Cluster overview, the page k9w opens on (also :ov, :home)"],
  [":bm", "Bookmarks of this browser (also :bookmarks); shift-b on a list adds one"],
  [":term", "Terminal tabs: shells and debug sessions, which keep running in the background (also :terms, :terminals)"],
  [":ctx [id]", "Cluster picker, or switch to cluster <id> (also :context, :cluster)"],
  [":theme", "Theme picker (live preview)"],
  [":theme <name>|auto", "Set a theme; auto follows the OS"],
  [":ai", "The assistant (also :assistant)", "ai"],
  [":aikeys", "My API keys for the assistant", "ai"],
  [":admin [section]", "Admin console", "admin"],
  [":users", "Accounts", "admin"],
  [":settings", "Server settings", "admin"],
  [":aiadmin", "Assistant administration", "admin"],
  [":backup", "Backup and restore", "admin"],
  [":stats", "Statistics (also :statistics)", "admin"],
  [":audit", "Audit log", "admin"],
  [":profile [section]", "Your account, security, chat apps, preferences, AI, activity and statistics (also :me)"],
  [":activity", "Your recent sign-ins, security events and changes (Profile › Activity)"],
  [":passwd", "Change your password (when you signed in)"],
  [":passkeys", "My passkeys: add, rename, delete (Profile › Security)"],
  [":sessions", "My sessions: where you are signed in, end the others (Profile › Security)"],
  [":telegram", "Chat app pairing: pair or unpair Telegram or Mattermost-compatible accounts (also :tg, :chat)"],
  [":logout", "Sign out"],
  [":logout-all", "Sign out everywhere"],
  [":q", "How to leave: k9w runs in a browser tab (also :quit)"],
  [":help", "This help"],
  [":guide", "User guide"],
  [":about", "About k9w: version, license, repository (also :version)"],
];

export function commandRows(o: CommandHelpOpts): [string, string][] {
  return COMMANDS.filter(([, , needs]) => !needs || o[needs]).map(([c, d]) => [c, d]);
}
