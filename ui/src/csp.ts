/** readCSPNonce validates the server-provided nonce before any dynamic component styles are inserted. */
export function readCSPNonce(document: Document): string {
  const nonce = document.querySelector<HTMLMetaElement>('meta[name="csp-nonce"]')?.content ?? "";
  if (!/^[A-Za-z0-9_-]{43}$/.test(nonce)) throw new Error("Varve UI requires a valid CSP nonce");

  return nonce;
}
