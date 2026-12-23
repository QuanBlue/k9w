// Hands a made file to the browser: as a download, or as an image on the clipboard.

export function downloadBlob(name: string, blob: Blob): void {
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.rel = "noopener";
  document.body.append(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 10_000);
}

/** Takes the promise, not the image: Safari wants the clipboard call inside the click itself. */
export async function copyImage(png: Promise<Blob>): Promise<void> {
  if (!navigator.clipboard?.write || typeof ClipboardItem === "undefined") throw new Error("the browser allows it on https only; save it instead (i)");
  await navigator.clipboard.write([new ClipboardItem({ "image/png": png })]);
}
