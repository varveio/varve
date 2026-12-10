import { LocationLink } from "../components/LocationLink";
import { Notice } from "../components/ui/region";

/** PageNotFound is the app's one answer to an address that names nothing. */
export function PageNotFound() {
  return <Notice kind="warning"><span>Page not found.</span> <LocationLink className="underline underline-offset-4" href="/">Go to the start</LocationLink></Notice>;
}
