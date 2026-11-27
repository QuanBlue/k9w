// Resources the UI can show. M0 knows pods only; M1 replaces this with
// /api/resources discovery.

export interface ResourceInfo {
  /** Plural, as used in the URL. */
  resource: string;
  /** Title shown above the table. */
  title: string;
  /** Wire gvr; the core group segment is omitted (docs/api.md A.2). */
  gvr: string;
  aliases: string[];
}

const RESOURCES: ResourceInfo[] = [{ resource: "pods", title: "Pods", gvr: "v1/pods", aliases: ["pod", "po"] }];

export function lookupResource(name: string): ResourceInfo | undefined {
  const n = name.toLowerCase();
  return RESOURCES.find((r) => r.resource === n || r.aliases.includes(n));
}
