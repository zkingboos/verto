import * as React from "react";
import { CheckCircle2, CircleAlert, Info, X } from "lucide-react";

import { cn } from "@/lib/utils";

// Minimal toast system: a module-level store plus a <Toaster /> mounted once
// in app.jsx. Call toast.error("...") / toast.success("...") from anywhere.

let toasts = [];
let nextId = 1;
const listeners = new Set();

function emit() {
  for (const l of listeners) l(toasts);
}

function dismiss(id) {
  toasts = toasts.filter((t) => t.id !== id);
  emit();
}

function push(variant, message, { duration } = {}) {
  const text = String(message ?? "").trim();
  if (!text) return null;
  // Collapse repeats of the same visible message.
  const existing = toasts.find((t) => t.variant === variant && t.message === text);
  if (existing) dismiss(existing.id);
  const id = nextId++;
  toasts = [...toasts, { id, variant, message: text, duration: duration ?? (variant === "error" ? 8000 : 4000) }].slice(-4);
  emit();
  return id;
}

export const toast = Object.assign((message, opts) => push("info", message, opts), {
  error: (message, opts) => push("error", message, opts),
  success: (message, opts) => push("success", message, opts),
  info: (message, opts) => push("info", message, opts),
  dismiss,
});

const icons = { error: CircleAlert, success: CheckCircle2, info: Info };
const styles = {
  error: "border-destructive/30 text-destructive [&_svg:first-child]:text-destructive",
  success: "border-emerald-200 text-emerald-800 [&_svg:first-child]:text-emerald-600",
  info: "border-border text-foreground",
};

function ToastItem({ t }) {
  React.useEffect(() => {
    const timer = setTimeout(() => dismiss(t.id), t.duration);
    return () => clearTimeout(timer);
  }, [t.id, t.duration]);
  const Icon = icons[t.variant] || Info;
  return (
    <div
      role={t.variant === "error" ? "alert" : "status"}
      data-slot="toast"
      data-variant={t.variant}
      className={cn(
        "pointer-events-auto flex w-full items-start gap-2.5 rounded-lg border bg-card px-3.5 py-3 text-sm shadow-lg animate-in fade-in slide-in-from-bottom-2",
        styles[t.variant],
      )}
    >
      <Icon className="mt-0.5 size-4 shrink-0" />
      <p className="min-w-0 flex-1 break-words text-card-foreground">{t.message}</p>
      <button
        type="button"
        aria-label="Dismiss"
        onClick={() => dismiss(t.id)}
        className="-mr-1 shrink-0 rounded p-0.5 text-muted-foreground hover:text-foreground"
      >
        <X className="size-4" />
      </button>
    </div>
  );
}

export function Toaster() {
  const [items, setItems] = React.useState(toasts);
  React.useEffect(() => {
    listeners.add(setItems);
    setItems(toasts);
    return () => listeners.delete(setItems);
  }, []);
  return (
    <div
      aria-live="polite"
      data-slot="toaster"
      className="pointer-events-none fixed inset-x-3 bottom-3 z-[100] flex flex-col gap-2 sm:inset-x-auto sm:right-4 sm:bottom-4 sm:w-96"
    >
      {items.map((t) => (
        <ToastItem key={t.id} t={t} />
      ))}
    </div>
  );
}
