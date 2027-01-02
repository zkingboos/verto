import { Fragment, useEffect, useState } from "react";
import { Head, Link, router, usePage } from "@inertiajs/react";
import {
  Check,
  CheckCircle2,
  ChevronsUpDown,
  CircleAlert,
  Copy,
  DatabaseBackup,
  Globe,
  Layers,
  LayoutGrid,
  LogOut,
  Plug,
  Plus,
  RefreshCw,
  ScrollText,
  Server,
  ShieldX,
  TriangleAlert,
  Users,
} from "lucide-react";

import { Alert, AlertDescription } from "@/components/ui/alert";
import {
  Avatar,
  AvatarFallback,
  AvatarImage,
} from "@/components/ui/avatar";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Badge as UIBadge } from "@/components/ui/badge";
import { useIsMobile } from "@/hooks/use-mobile";
import { Breadcrumb, BreadcrumbItem, BreadcrumbLink, BreadcrumbList, BreadcrumbPage, BreadcrumbSeparator } from "@/components/ui/breadcrumb";
import { Button } from "@/components/ui/button";
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Separator } from "@/components/ui/separator";
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarInset,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarProvider,
  SidebarRail,
  SidebarTrigger,
} from "@/components/ui/sidebar";
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";

// `show` hides what the signed-in user may not open; the server enforces it.
const navItems = [
  { key: "workspaces", href: "/", label: "Workspaces", icon: LayoutGrid, show: () => true },
  { key: "clusters", href: "/clusters", label: "Clusters", icon: Server, show: (can) => can["cluster:read"] },
  {
    key: "services",
    href: "/settings/services",
    label: "Services",
    icon: Layers,
    show: (can) => can["settings:services_manage"] || can["cluster:services_manage"],
  },
  {
    key: "domains",
    href: "/settings/domains",
    label: "Domains",
    icon: Globe,
    show: (can) => can["settings:integrations_manage"],
  },
  {
    key: "integrations",
    href: "/settings/integrations",
    label: "Integrations",
    icon: Plug,
    show: (can) => can["settings:integrations_manage"],
  },
  { key: "users", href: "/settings/users", label: "Users", icon: Users, show: (_, chrome) => chrome.ManageUsers },
  { key: "audit", href: "/settings/audit", label: "Audit log", icon: ScrollText, show: (can) => can["settings:audit_read"] },
  { key: "backups", href: "/settings/backups", label: "Backups", icon: DatabaseBackup, show: (_, chrome) => chrome.SuperAdmin },
];

// useCan returns the permissions held on the current page's resource.
export function useCan() {
  return usePage().props.can || {};
}

export function LogoMark({ className, variant = "auto" }) {
  const dockClass =
    variant === "dark"
      ? "fill-[#f6f5f1]"
      : "fill-[#141518] dark:fill-[#f6f5f1]";
  const ribClass =
    variant === "dark"
      ? "fill-[#141518]"
      : "fill-[#f6f5f1] dark:fill-[#141518]";

  return (
    <svg
      viewBox="0 0 512 512"
      xmlns="http://www.w3.org/2000/svg"
      aria-hidden="true"
      className={cn("size-8 shrink-0", className)}
    >
      <rect x="234" y="48" width="44" height="218" rx="3" fill="#ea580c" />
      <path d="M118 164 H196 L256 254 L316 164 H394 L256 346 Z" fill="#ea580c" />
      <path className={dockClass} d="M72 284 H108 V404 H404 V284 H440 V440 H72 Z" />
      <rect className={dockClass} x="56" y="392" width="58" height="58" rx="8" />
      <rect className={dockClass} x="398" y="392" width="58" height="58" rx="8" />
      <rect className={ribClass} x="164" y="412" width="18" height="16" rx="2" opacity="0.5" />
      <rect className={ribClass} x="247" y="412" width="18" height="16" rx="2" opacity="0.5" />
      <rect className={ribClass} x="330" y="412" width="18" height="16" rx="2" opacity="0.5" />
    </svg>
  );
}

export function GitHubMark({ className }) {
  return (
    <svg viewBox="0 0 24 24" aria-hidden="true" className={cn("size-4 fill-current", className)}>
      <path d="M12 .5C5.65.5.5 5.65.5 12c0 5.08 3.29 9.39 7.86 10.91.58.11.79-.25.79-.55v-2.15c-3.2.7-3.87-1.36-3.87-1.36-.52-1.33-1.28-1.68-1.28-1.68-1.04-.71.08-.7.08-.7 1.15.08 1.76 1.18 1.76 1.18 1.03 1.76 2.7 1.25 3.35.96.1-.75.4-1.25.73-1.54-2.55-.29-5.24-1.28-5.24-5.68 0-1.26.45-2.28 1.18-3.09-.12-.29-.51-1.46.11-3.04 0 0 .96-.31 3.15 1.18a10.9 10.9 0 0 1 2.87-.39c.97 0 1.96.13 2.87.39 2.19-1.49 3.14-1.18 3.14-1.18.63 1.58.24 2.75.12 3.04.74.81 1.18 1.83 1.18 3.09 0 4.41-2.69 5.38-5.25 5.67.41.36.78 1.06.78 2.14v3.17c0 .31.21.67.8.55A11.51 11.51 0 0 0 23.5 12C23.5 5.65 18.35.5 12 .5Z" />
    </svg>
  );
}

export function workspaceInitials(name = "") {
  const parts = String(name)
    .trim()
    .split(/[-_\s]+/)
    .filter(Boolean);
  if (parts.length >= 2) {
    return (parts[0][0] + parts[1][0]).toUpperCase();
  }
  const clean = String(name).trim().replace(/[^a-zA-Z0-9]/g, "");
  return (clean.slice(0, 2) || "W").toUpperCase();
}

export function WorkspaceAvatar({ name = "", src = "", size = "default", className }) {
  return (
    <Avatar size={size} className={cn("rounded-lg after:rounded-lg", className)}>
      {src ? (
        <AvatarImage src={src} alt={name || "Workspace"} className="rounded-lg" />
      ) : null}
      <AvatarFallback className="rounded-lg bg-primary/10 font-semibold text-primary">
        {workspaceInitials(name)}
      </AvatarFallback>
    </Avatar>
  );
}

export function Layout({ children }) {
  const { props } = usePage();
  const {
    title = "Verto",
    active = "",
    census = {},
    chrome = {},
    refresh = false,
    sidebarWorkspaces = [],
    currentWorkspace = "",
    can = {},
  } = props;
  const activeWs = sidebarWorkspaces.find((w) => w.Name === currentWorkspace);
  const isMobile = useIsMobile();

  const online = census?.Online ?? 0;
  const total = census?.Total ?? 0;
  const user = chrome?.User ?? "";
  const initials =
    user
      .trim()
      .split(/\s+/)
      .map((part) => part[0])
      .join("")
      .slice(0, 2)
      .toUpperCase() || "V";

  useEffect(() => {
    if (!refresh) return undefined;
    const id = window.setInterval(() => {
      router.reload({ preserveScroll: true });
    }, 5000);
    return () => window.clearInterval(id);
  }, [refresh]);

  const censusTone =
    total > 0 && online === total
      ? "bg-emerald-500"
      : online > 0
        ? "bg-amber-500"
        : "bg-muted-foreground/40";

  return (
    <TooltipProvider delayDuration={200}>
      <SidebarProvider>
        <Head title={title} />
        <Sidebar variant="inset" collapsible="icon">
          <SidebarHeader className="pt-2">
            <Link
              href="/"
              className="flex items-center gap-2.5 rounded-lg px-1.5 py-1.5 text-sidebar-foreground outline-none transition-colors hover:bg-sidebar-accent focus-visible:ring-2 focus-visible:ring-sidebar-ring group-data-[collapsible=icon]:justify-center"
            >
              <LogoMark variant="dark" />
              <span className="flex min-w-0 flex-col group-data-[collapsible=icon]:hidden">
                <span className="truncate text-sm font-semibold tracking-tight text-white">Verto</span>
                <span className="truncate text-[10px] tracking-[0.16em] text-sidebar-foreground/50 uppercase">
                  central + agent
                </span>
              </span>
            </Link>
          </SidebarHeader>
          <SidebarContent>
            <SidebarGroup>
              <SidebarGroupLabel>Workspace</SidebarGroupLabel>
              <SidebarGroupContent>
                <SidebarMenu>
                  <SidebarMenuItem>
                    <DropdownMenu>
                      <DropdownMenuTrigger asChild>
                        <SidebarMenuButton
                          size="lg"
                          tooltip={activeWs ? activeWs.Name : "Switch workspace"}
                          className="h-10 rounded-lg px-2 text-sidebar-foreground hover:bg-sidebar-accent hover:text-white data-[state=open]:bg-sidebar-accent"
                        >
                          <WorkspaceAvatar
                            name={activeWs ? activeWs.Name : "Verto"}
                            src={activeWs?.AvatarURL}
                            size="sm"
                            className="shrink-0"
                          />
                          <div className="grid flex-1 text-left text-xs leading-tight group-data-[collapsible=icon]:hidden">
                            <span className="truncate font-medium text-white">
                              {activeWs ? activeWs.Name : "All workspaces"}
                            </span>
                            <span className="truncate text-[10px] text-sidebar-foreground/55">
                              {activeWs ? activeWs.Cluster : `${sidebarWorkspaces.length} total`}
                            </span>
                          </div>
                          <ChevronsUpDown className="ml-auto size-3.5 text-sidebar-foreground/55 group-data-[collapsible=icon]:hidden" />
                        </SidebarMenuButton>
                      </DropdownMenuTrigger>
                      <DropdownMenuContent
                        className="w-64 max-w-[calc(100vw-1rem)] rounded-lg"
                        align="start"
                        side={isMobile ? "bottom" : "right"}
                        sideOffset={6}
                        collisionPadding={8}
                      >
                        <DropdownMenuLabel className="text-xs text-muted-foreground">
                          Workspaces
                        </DropdownMenuLabel>
                        {sidebarWorkspaces.map((ws) => (
                          <DropdownMenuItem key={ws.Name} asChild>
                            <Link href={"/workspaces/" + ws.Name} className="flex items-center gap-2">
                              <WorkspaceAvatar name={ws.Name} src={ws.AvatarURL} size="sm" />
                              <span className="min-w-0 flex-1 truncate font-medium">{ws.Name}</span>
                              <span className="max-w-20 truncate font-mono text-[10px] text-muted-foreground">
                                {ws.Cluster}
                              </span>
                            </Link>
                          </DropdownMenuItem>
                        ))}
                        {chrome.CreateWorkspace ? (
                          <>
                            {sidebarWorkspaces.length > 0 ? <DropdownMenuSeparator /> : null}
                            <DropdownMenuItem asChild>
                              <Link href="/workspaces/new" className="flex items-center gap-2">
                                <Plus className="size-3.5" />
                                <span>New workspace</span>
                              </Link>
                            </DropdownMenuItem>
                          </>
                        ) : null}
                      </DropdownMenuContent>
                    </DropdownMenu>
                  </SidebarMenuItem>
                </SidebarMenu>
              </SidebarGroupContent>
            </SidebarGroup>
            <SidebarGroup>
              <SidebarGroupLabel>Platform</SidebarGroupLabel>
              <SidebarGroupContent>
                <SidebarMenu className="gap-0.5">
                  {navItems.filter((item) => item.show(can, chrome)).map((item) => {
                    const Icon = item.icon;
                    return (
                      <SidebarMenuItem key={item.key}>
                        <SidebarMenuButton
                          asChild
                          isActive={active === item.key}
                          tooltip={item.label}
                          className="h-9 rounded-lg px-2.5 text-sidebar-foreground/75 hover:bg-sidebar-accent hover:text-white data-active:bg-sidebar-accent data-active:text-white [&>svg]:text-sidebar-foreground/55 data-active:[&>svg]:text-sidebar-primary"
                        >
                          <Link href={item.href}>
                            <Icon />
                            <span>{item.label}</span>
                          </Link>
                        </SidebarMenuButton>
                      </SidebarMenuItem>
                    );
                  })}
                </SidebarMenu>
              </SidebarGroupContent>
            </SidebarGroup>
          </SidebarContent>
          <SidebarFooter className="pb-3">
            {chrome.AuthEnabled ? (
              <div className="flex items-center gap-2.5 rounded-lg border border-sidebar-border bg-white/[0.03] p-2 group-data-[collapsible=icon]:justify-center group-data-[collapsible=icon]:border-transparent group-data-[collapsible=icon]:bg-transparent group-data-[collapsible=icon]:p-0">
                <Avatar className="size-8 shrink-0 ring-1 ring-sidebar-border">
                  {chrome.AvatarURL ? <AvatarImage src={chrome.AvatarURL} alt="" /> : null}
                  <AvatarFallback className="bg-sidebar-accent text-[11px] font-semibold text-white">
                    {initials}
                  </AvatarFallback>
                </Avatar>
                <div className="min-w-0 flex-1 group-data-[collapsible=icon]:hidden">
                  <p className="truncate text-[10px] tracking-wider text-sidebar-foreground/45 uppercase">
                    signed in as
                  </p>
                  <p className="truncate text-xs font-medium text-white">{user}</p>
                </div>
                <form method="post" action="/logout" className="group-data-[collapsible=icon]:hidden">
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <Button
                        type="submit"
                        variant="ghost"
                        size="icon-sm"
                        aria-label="Log out"
                        className="text-sidebar-foreground/65 hover:bg-sidebar-accent hover:text-white"
                      >
                        <LogOut />
                      </Button>
                    </TooltipTrigger>
                    <TooltipContent side="top">Log out</TooltipContent>
                  </Tooltip>
                </form>
              </div>
            ) : (
              <div className="px-2 text-[11px] text-sidebar-foreground/45 group-data-[collapsible=icon]:hidden">
                Verto v0.1.0
              </div>
            )}
          </SidebarFooter>
          <SidebarRail />
        </Sidebar>
        <SidebarInset className="min-w-0">
          <header className="flex h-14 shrink-0 items-center gap-2 border-b border-border/70 bg-background px-4 md:rounded-t-xl md:px-6">
            <SidebarTrigger className="-ml-1" />
            <Separator orientation="vertical" className="mr-1 data-[orientation=vertical]:h-4" />
            <div className="min-w-0 flex-1">
              <h1 className="truncate text-sm font-semibold tracking-tight md:text-[15px]">{title}</h1>
              <p className="hidden truncate text-[11px] text-muted-foreground sm:block">
                lightweight deploy · central + agent
              </p>
            </div>
            <div className="flex items-center gap-2">
              {refresh ? (
                <Badge tone="brand" className="hidden gap-1 sm:inline-flex">
                  <RefreshCw className="size-3 animate-spin" />
                  live
                </Badge>
              ) : null}
              {can["cluster:read"] ? (
                <UIBadge
                  variant="outline"
                  className="h-6 gap-1.5 bg-card px-2.5 text-xs font-medium text-foreground"
                >
                  <span className={cn("inline-flex size-1.5 rounded-full", censusTone)} />
                  agents {online}/{total}
                </UIBadge>
              ) : null}
            </div>
          </header>
          <div className="mx-auto w-full max-w-[1440px] flex-1 p-4 md:p-6 lg:p-8">{children}</div>
        </SidebarInset>
      </SidebarProvider>
    </TooltipProvider>
  );
}

// ForbiddenPage explains a 403 without revealing whether the resource exists.
export function ForbiddenPage({ requires = "" }) {
  return (
    <Layout>
      <Empty icon={ShieldX} className="py-16">
        <p className="mb-1 text-base font-semibold text-foreground">You don&apos;t have access to this page</p>
        <p>
          {requires ? (
            <>
              It needs the <Code>{requires}</Code> permission.{" "}
            </>
          ) : null}
          Ask an administrator of this Verto instance if you need it.
        </p>
        <ButtonLink href="/" variant="outline" size="sm" className="mt-4">
          Back to workspaces
        </ButtonLink>
      </Empty>
    </Layout>
  );
}

export function Section({
  title,
  description,
  action,
  children,
  className,
  contentClassName,
  headerClassName,
  hidden = false,
}) {
  if (hidden) return null;
  const hasHeader = title || description || action;
  return (
    <Card className={className}>
      {hasHeader ? (
        <CardHeader className={cn(headerClassName)}>
          {title ? <CardTitle>{title}</CardTitle> : null}
          {description ? <CardDescription>{description}</CardDescription> : null}
          {action ? <CardAction className="flex flex-wrap items-center gap-2">{action}</CardAction> : null}
        </CardHeader>
      ) : null}
      <CardContent className={cn(contentClassName)}>{children}</CardContent>
    </Card>
  );
}

const badgeTones = {
  brand: "border-transparent bg-orange-100 text-orange-800",
  ok: "border-transparent bg-emerald-100 text-emerald-800",
  warn: "border-transparent bg-amber-100 text-amber-900",
  err: "border-transparent bg-red-100 text-red-800",
  auto: "border-transparent bg-sky-100 text-sky-800",
  manual: "border-transparent bg-violet-100 text-violet-800",
};

export function Badge({ tone = "", variant = "secondary", className, ...props }) {
  const toneClass = badgeTones[tone];
  return (
    <UIBadge
      variant={toneClass ? "outline" : variant}
      className={cn("font-medium", toneClass, className)}
      {...props}
    />
  );
}

const dotTones = {
  ok: "bg-emerald-500",
  warn: "bg-amber-500",
  err: "bg-red-500",
  roll: "animate-pulse bg-orange-500",
  "": "bg-muted-foreground/45",
};

export function Dot({ tone = "", className }) {
  return (
    <span
      className={cn(
        "inline-block size-2 shrink-0 rounded-full",
        dotTones[tone] ?? dotTones[""],
        className,
      )}
    />
  );
}

export function Field({ label, htmlFor, hint, children, className = "" }) {
  return (
    <div className={cn("grid gap-2", className)}>
      {label ? <Label htmlFor={htmlFor}>{label}</Label> : null}
      {children}
      {hint ? <p className="text-xs leading-relaxed text-muted-foreground">{hint}</p> : null}
    </div>
  );
}

export function SelectBox({
  id,
  name,
  value,
  defaultValue,
  onValueChange,
  placeholder,
  options = [],
  className,
  required,
  disabled,
  ariaLabel,
}) {
  return (
    <Select
      name={name}
      value={value}
      defaultValue={defaultValue}
      onValueChange={onValueChange}
      required={required}
      disabled={disabled}
    >
      <SelectTrigger id={id} className={cn("w-full", className)} aria-label={ariaLabel}>
        <SelectValue placeholder={placeholder} />
      </SelectTrigger>
      <SelectContent position="popper">
        {options.map((option) => (
          <SelectItem
            key={String(option.value)}
            value={String(option.value)}
            disabled={option.disabled}
          >
            {option.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

export function ButtonLink({ href, children, external, ...props }) {
  const isExternal = external ?? /^https?:\/\//.test(href);
  return (
    <Button asChild {...props}>
      {isExternal ? <a href={href}>{children}</a> : <Link href={href}>{children}</Link>}
    </Button>
  );
}

export function PageBreadcrumb({ items = [], current, children, className }) {
  return (
    <Breadcrumb className={cn("mb-4", className)}>
      <BreadcrumbList className="min-w-0">
        {items.map((item, i) => (
          <Fragment key={i}>
            <BreadcrumbItem className="max-w-full min-w-0 [overflow-wrap:anywhere]">
              {item.href ? (
                <BreadcrumbLink asChild>
                  <Link href={item.href}>{item.label}</Link>
                </BreadcrumbLink>
              ) : (
                <span>{item.label}</span>
              )}
            </BreadcrumbItem>
            <BreadcrumbSeparator />
          </Fragment>
        ))}
        {current !== undefined && current !== null && current !== "" ? (
          <BreadcrumbItem className="max-w-full min-w-0 flex-wrap gap-2 [overflow-wrap:anywhere]">
            <BreadcrumbPage className="font-medium text-foreground">{current}</BreadcrumbPage>
            {children}
          </BreadcrumbItem>
        ) : (
          children
        )}
      </BreadcrumbList>
    </Breadcrumb>
  );
}

export function Empty({ children, icon: Icon, className }) {
  return (
    <div
      className={cn(
        "flex flex-col items-center justify-center gap-2 rounded-lg border border-dashed border-border bg-muted/30 px-6 py-10 text-center",
        className,
      )}
    >
      {Icon ? (
        <span className="flex size-10 items-center justify-center rounded-full bg-card text-muted-foreground ring-1 ring-border">
          <Icon className="size-5" />
        </span>
      ) : null}
      <div className="max-w-md text-sm text-muted-foreground">{children}</div>
    </div>
  );
}

export function ErrBanner({ children, className = "" }) {
  return (
    <Alert variant="destructive" className={className}>
      <CircleAlert />
      <AlertDescription className="text-destructive">{children}</AlertDescription>
    </Alert>
  );
}

export function OkBanner({ children, className = "" }) {
  return (
    <Alert variant="success" className={className}>
      <CheckCircle2 />
      <AlertDescription className="font-medium text-emerald-800">{children}</AlertDescription>
    </Alert>
  );
}

export function WarnBanner({ children, className = "" }) {
  return (
    <Alert variant="warning" className={className}>
      <TriangleAlert />
      <AlertDescription className="text-amber-900">{children}</AlertDescription>
    </Alert>
  );
}

export function Sub({ children, className = "" }) {
  return <div className={cn("min-w-0 text-xs leading-relaxed text-muted-foreground [overflow-wrap:anywhere]", className)}>{children}</div>;
}

export function Code({ children, className = "" }) {
  return (
    <code
      className={cn(
        "rounded-md border border-border bg-muted px-1.5 py-0.5 font-mono text-[11.5px] text-foreground/85 [overflow-wrap:anywhere]",
        className,
      )}
    >
      {children}
    </code>
  );
}

export function Actions({ children, className = "" }) {
  return <div className={cn("flex flex-wrap items-center gap-2", className)}>{children}</div>;
}

export function PreBlock({ children, className = "" }) {
  return (
    <pre
      className={cn(
        "overflow-auto whitespace-pre-wrap break-words rounded-lg border border-zinc-800 bg-zinc-950 px-4 py-3 font-mono text-[12.5px] leading-relaxed text-zinc-200 shadow-inner",
        className,
      )}
    >
      {children}
    </pre>
  );
}

// useCopy returns whether value was just copied and the function copying it.
function useCopy(value) {
  const [copied, setCopied] = useState(false);
  const done = () => {
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1800);
  };
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      done();
    } catch {
      // Fallback for restricted/non-secure contexts (e.g. local http).
      const el = document.createElement("textarea");
      el.value = value;
      el.setAttribute("readonly", "");
      el.style.position = "fixed";
      el.style.opacity = "0";
      document.body.appendChild(el);
      el.select();
      try {
        document.execCommand("copy");
        done();
      } finally {
        document.body.removeChild(el);
      }
    }
  };
  return [copied, copy];
}

function CopyButton({ value }) {
  const [copied, copy] = useCopy(value);
  return (
    <Button type="button" variant="outline" size="xs" onClick={copy} className="shrink-0 gap-1.5">
      {copied ? <Check className="size-3 text-emerald-600" /> : <Copy className="size-3" />}
      {copied ? "Copied" : "Copy"}
    </Button>
  );
}

export function CopyBox({ label, value }) {
  return (
    <div className="rounded-lg border border-border bg-muted/40 p-2.5">
      {label ? (
        <div className="mb-1.5 text-[11px] font-medium tracking-wide text-muted-foreground uppercase">
          {label}
        </div>
      ) : null}
      <div className="flex items-center gap-2">
        <code className="min-w-0 flex-1 truncate rounded bg-background px-2 py-1.5 font-mono text-[12px] text-foreground ring-1 ring-border">
          {value}
        </code>
        <CopyButton value={value} />
      </div>
    </div>
  );
}

// CodeBlock is multi-line copyable configuration.
export function CodeBlock({ code, hint }) {
  return (
    <div className="grid gap-2">
      <div className="flex items-start justify-between gap-3">
        <p className="text-xs leading-relaxed text-muted-foreground">{hint}</p>
        <CopyButton value={code} />
      </div>
      <PreBlock className="max-h-96 whitespace-pre break-normal">
        <code>{code}</code>
      </PreBlock>
    </div>
  );
}

// ChoiceCard is a radio button with a title and an explanation.
export function ChoiceCard({ name, value, checked, onChange, icon: Icon, title, badge, disabled, children }) {
  return (
    <label
      className={cn(
        "flex cursor-pointer items-start gap-3 rounded-xl border border-border bg-card p-4 transition-colors has-focus-visible:ring-3 has-focus-visible:ring-ring/50",
        checked ? "border-primary bg-primary/5 ring-1 ring-primary/30" : "hover:border-primary/40",
        disabled && "cursor-not-allowed opacity-60 hover:border-border",
      )}
    >
      <input
        type="radio"
        name={name}
        value={value}
        checked={checked}
        disabled={disabled}
        onChange={() => onChange(value)}
        className="mt-1 size-4 shrink-0 accent-primary outline-none"
      />
      <span className="grid min-w-0 flex-1 gap-1">
        <span className="flex flex-wrap items-center gap-2 text-sm font-medium">
          {Icon ? <Icon className="size-4 text-primary" /> : null}
          {title}
          {badge ? <Badge tone="brand">{badge}</Badge> : null}
        </span>
        <span className="text-xs leading-relaxed text-muted-foreground">{children}</span>
      </span>
    </label>
  );
}

export function PersonAvatar({ login = "", src = "", className }) {
  return (
    <Avatar className={cn("size-8", className)}>
      {src ? <AvatarImage src={src} alt="" /> : null}
      <AvatarFallback className="bg-primary/10 text-xs font-semibold text-primary">
        {login.slice(0, 2).toUpperCase()}
      </AvatarFallback>
    </Avatar>
  );
}

export { AlertDescription };
