import { useEffect } from "react";
import { Head, Link, router, usePage } from "@inertiajs/react";

export const inputClass =
  "w-full rounded-md border border-line bg-white px-3 py-2 text-sm text-ink outline-none transition focus:border-brand focus:ring-2 focus:ring-brand/20";
export const btnBase =
  "inline-flex items-center justify-center gap-1.5 rounded-md border border-line bg-white px-3.5 py-2 text-sm font-medium text-ink transition hover:bg-canvas disabled:opacity-50";
export const btnPrimary =
  "border-brand bg-brand text-white hover:border-brand-dark hover:bg-brand-dark";
export const btnSmall = "px-2.5 py-1.5 text-xs";
export const cardClass = "rounded-xl border border-line bg-white p-5 shadow-sm";
export const thClass =
  "whitespace-nowrap border-b border-line px-3 py-2 text-left text-[11px] font-semibold uppercase tracking-wide text-dim";
export const tdClass = "border-b border-line/70 px-3 py-2 align-top text-sm";

const navItems = [
  { key: "workspaces", href: "/", label: "Workspaces" },
  { key: "clusters", href: "/clusters", label: "Clusters" },
  { key: "domains", href: "/settings/domains", label: "Domains" },
  { key: "integrations", href: "/settings/integrations", label: "Integrations" },
];

export function Layout({ children }) {
  const { props } = usePage();
  const {
    title = "Verto",
    active = "",
    census = { Online: 0, Total: 0 },
    chrome = {},
    refresh = false,
  } = props;

  useEffect(() => {
    if (!refresh) return undefined;
    const id = window.setInterval(() => {
      router.reload({ preserveScroll: true });
    }, 5000);
    return () => window.clearInterval(id);
  }, [refresh]);

  return (
    <div className="flex min-h-screen flex-col bg-canvas text-ink md:flex-row">
      <Head title={title} />
      <aside className="flex shrink-0 flex-col bg-side p-3 text-side-txt md:min-h-screen md:w-52">
        <div className="mb-4 flex items-center justify-between gap-3">
          <Link href="/" className="flex items-center gap-2.5 px-2 py-1">
            <span className="flex h-8 w-8 items-center justify-center rounded-lg bg-brand text-[17px] font-extrabold text-white">
              V
            </span>
            <b className="text-base text-white">Verto</b>
          </Link>
        </div>
        <nav className="flex gap-1 md:flex-col md:gap-0.5">
          {navItems.map((item) => (
            <Link
              key={item.key}
              href={item.href}
              className={
                "rounded-md px-3 py-2 text-sm transition " +
                (active === item.key
                  ? "bg-white/10 font-medium text-white"
                  : "hover:bg-white/5 hover:text-white")
              }
            >
              {item.label}
            </Link>
          ))}
        </nav>
        <div className="mt-auto hidden px-2 pt-4 text-xs leading-relaxed md:block">
          {chrome.AuthEnabled ? (
            <>
              <div>
                signed in as <b className="text-white">{chrome.User}</b>
              </div>
              <form method="post" action="/logout" className="mt-1.5">
                <button type="submit" className={btnBase + " " + btnSmall}>
                  Log out
                </button>
              </form>
            </>
          ) : (
            "Verto v0.1.0"
          )}
        </div>
      </aside>
      <main className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center justify-between gap-3 border-b border-line bg-white px-5 py-4 md:px-7">
          <h1 className="text-lg font-semibold text-ink">
            {title}{" "}
            <small className="ml-1 text-xs font-normal text-faint">
              lightweight deploy · central + agent
            </small>
          </h1>
          <div className="flex items-center gap-1.5 text-xs text-dim">
            <b className="text-brand">●</b>
            <span>
              agents: {census?.Online ?? 0}/{census?.Total ?? 0}
            </span>
          </div>
        </div>
        <div className="p-5 md:p-7">{children}</div>
      </main>
    </div>
  );
}

export function Card({ children, className = "" }) {
  return <div className={cardClass + " " + className}>{children}</div>;
}

export function Btn({
  href,
  children,
  primary = false,
  small = false,
  className = "",
  type = "button",
  ...rest
}) {
  const cls =
    btnBase +
    (primary ? " " + btnPrimary : "") +
    (small ? " " + btnSmall : "") +
    (className ? " " + className : "");
  if (href) {
    if (href.startsWith("http")) {
      return (
        <a href={href} className={cls} {...rest}>
          {children}
        </a>
      );
    }
    return (
      <Link href={href} className={cls} {...rest}>
        {children}
      </Link>
    );
  }
  return (
    <button type={type} className={cls} {...rest}>
      {children}
    </button>
  );
}

export function Badge({ children, tone = "" }) {
  const tones = {
    brand: "border-orange-200 bg-orange-50 text-orange-700",
    ok: "border-green-200 bg-green-50 text-good",
    warn: "border-amber-200 bg-amber-50 text-warn",
    err: "border-red-200 bg-red-50 text-bad",
    auto: "border-sky-200 bg-sky-50 text-info",
    manual: "border-violet-200 bg-violet-50 text-violet-700",
  };
  return (
    <span
      className={
        "inline-flex items-center rounded-full border border-line bg-canvas px-2 py-0.5 font-mono text-[11px] font-medium text-dim " +
        (tones[tone] || "")
      }
    >
      {children}
    </span>
  );
}

const dotTones = {
  ok: "bg-green-500",
  warn: "bg-amber-500",
  err: "bg-red-500",
  roll: "animate-pulse bg-brand",
  "": "bg-faint",
};

export function Dot({ tone = "" }) {
  return (
    <span
      className={
        "mr-1.5 inline-block h-2 w-2 shrink-0 rounded-full " +
        (dotTones[tone] || dotTones[""])
      }
    />
  );
}

export function Table({ children, className = "" }) {
  return (
    <div className={"overflow-x-auto " + className}>
      <table className="w-full border-collapse text-sm">{children}</table>
    </div>
  );
}

export function TRow({ children, className = "" }) {
  return (
    <tr className={"border-b border-line last:border-0 " + className}>
      {children}
    </tr>
  );
}

export function TH({ children, className = "" }) {
  return <th className={thClass + " " + className}>{children}</th>;
}

export function TD({ children, className = "" }) {
  return <td className={tdClass + " " + className}>{children}</td>;
}

export function Field({ label, htmlFor, hint, children, className = "" }) {
  return (
    <div className={"mb-3 " + className}>
      {label ? (
        <label htmlFor={htmlFor} className="mb-1.5 block text-sm font-medium text-ink">
          {label}
        </label>
      ) : null}
      {children}
      {hint ? <small className="mt-1 block text-xs text-dim">{hint}</small> : null}
    </div>
  );
}

export function Crumb({ children }) {
  return (
    <div className="mb-4 flex flex-wrap items-center gap-1.5 text-sm text-dim [&_a]:text-info [&_a:hover]:underline [&_b]:font-semibold [&_b]:text-ink">
      {children}
    </div>
  );
}

export function Empty({ children }) {
  return (
    <div className="rounded-lg border border-dashed border-line px-4 py-6 text-center text-sm text-dim">
      {children}
    </div>
  );
}

export function ErrBanner({ children, className = "" }) {
  return (
    <div
      className={
        "rounded-lg border border-red-200 bg-red-50 px-4 py-3 text-sm text-bad " + className
      }
    >
      {children}
    </div>
  );
}

export function OkBanner({ children, className = "" }) {
  return (
    <div
      className={
        "rounded-lg border border-green-200 bg-green-50 px-4 py-3 text-sm font-semibold text-good " +
        className
      }
    >
      {children}
    </div>
  );
}

export function Sub({ children, className = "" }) {
  return <div className={"mt-1 text-xs text-dim " + className}>{children}</div>;
}

export function Code({ children, className = "" }) {
  return (
    <code
      className={
        "rounded border border-line bg-gray-50 px-1.5 py-0.5 font-mono text-[11.5px] text-dim " +
        className
      }
    >
      {children}
    </code>
  );
}

export function Actions({ children, className = "" }) {
  return <div className={"mt-3 flex flex-wrap items-center gap-2 " + className}>{children}</div>;
}

export function PreBlock({ children, className = "" }) {
  return (
    <pre
      className={
        "overflow-auto whitespace-pre-wrap break-words rounded-lg bg-[#16181d] px-3.5 py-3 font-mono text-[12.5px] leading-relaxed text-[#d7dce3] " +
        className
      }
    >
      {children}
    </pre>
  );
}

export function PageCard({ title, children, className = "", right = null }) {
  return (
    <Card className={"mb-4 " + className}>
      <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
        <h3 className="text-[15px] font-semibold text-ink">{title}</h3>
        {right}
      </div>
      {children}
    </Card>
  );
}
