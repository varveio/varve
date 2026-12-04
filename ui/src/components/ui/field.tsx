import { useId, type ComponentProps } from "react";
import { Input } from "./input";

/** LabeledInput keeps validation and its visible label adjacent to the control. */
export function LabeledInput({ label, error, ...props }: ComponentProps<typeof Input> & { label: string; error?: string }) {
  const id = useId();
  return <div className="min-w-0 space-y-1"><label htmlFor={id} className="text-[13px] font-medium">{label}</label><Input {...props} id={id} aria-invalid={Boolean(error) || undefined} aria-describedby={error ? `${id}-error` : props["aria-describedby"]} />{error && <p className="notice notice-error" id={`${id}-error`} role="alert">{error}</p>}</div>;
}
