import { Moon, Sun } from "lucide-react";
import { Button } from "../components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuTrigger } from "../components/ui/dropdown-menu";
import { useColorScheme } from "./ColorSchemeProvider";

/** COLOR_SCHEME_LABELS names each scheme choice in the reader's words. */
export const COLOR_SCHEME_LABELS = { system: "System", light: "Light", dark: "Dark" } as const;
const modes = COLOR_SCHEME_LABELS;

/** ColorSchemeControl chooses a persisted scheme or follows the system preference. */
export function ColorSchemeControl() {
  const { mode, resolved, setMode } = useColorScheme();
  const Icon = resolved === "dark" ? Moon : Sun;
  const name = `Color scheme: ${modes[mode]}`;
  return <DropdownMenu>
    <DropdownMenuTrigger render={<Button variant="ghost" size="icon-sm" aria-label={name} title={name} />}><Icon /></DropdownMenuTrigger>
    <DropdownMenuContent align="end" aria-label="Color scheme">
      <DropdownMenuRadioGroup value={mode} onValueChange={(next) => setMode(next as keyof typeof modes)}>
        {Object.entries(modes).map(([value, label]) => <DropdownMenuRadioItem key={value} value={value}>{label}</DropdownMenuRadioItem>)}
      </DropdownMenuRadioGroup>
    </DropdownMenuContent>
  </DropdownMenu>;
}
