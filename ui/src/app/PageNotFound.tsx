import { Notice } from "../components/ui/region";

/** PageNotFound is the app's one answer to an address that names nothing. */
export function PageNotFound() {
  return <Notice kind="warning">Page not found.</Notice>;
}
