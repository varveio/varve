let current = false;

/**
 * clientsRead reports whether the API behind this page refuses to list, or read live, a Bucket
 * whose `reader` is `client`. It is `clients_read` of `/ui/config`, which `varve ui --endpoint`
 * sends. `varve ui` over its own record is the client, and reads such a Bucket itself.
 */
export function clientsRead(): boolean {
  return current;
}

/** setClientsRead keeps what the configuration gave. */
export function setClientsRead(next: boolean): void {
  current = next;
}
