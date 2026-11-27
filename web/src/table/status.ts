// Colour class for pod STATUS-like cells.

const ERROR = /err|backoff|fail|oomkilled|evicted|unknown|invalid|lost|deadline/i;

export function statusClass(text: string): string {
  if (ERROR.test(text)) return "st-err";
  if (text === "Running") return "st-ok";
  if (text === "Completed" || text === "Succeeded") return "st-done";
  if (text === "Terminating") return "st-term";
  return "st-warn"; // Pending, ContainerCreating, Init:0/1, PodInitializing...
}
