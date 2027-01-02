import { Fragment, useState } from "react";
import { ChevronDown, ChevronLeft, ChevronRight, ScrollText } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Badge, ButtonLink, Empty, Field, Layout, PreBlock, Section, SelectBox } from "../components";

const ANY = "any";
const METHODS = ["GET", "POST", "PUT", "PATCH", "DELETE"];
const STATUSES = [
  { value: "2xx", label: "2xx · succeeded" },
  { value: "3xx", label: "3xx · succeeded (form)" },
  { value: "4xx", label: "4xx · rejected" },
  { value: "403", label: "403 · no permission" },
  { value: "5xx", label: "5xx · failed" },
];
const ACTOR_LABELS = { user: "user", oidc: "GitHub Actions", deploy_token: "deploy token", system: "system" };

const statusTone = (s) => (s >= 500 ? "err" : s >= 400 ? "warn" : "ok");

function pageURL(filters, page) {
  const params = new URLSearchParams(Object.entries(filters).filter(([, v]) => v));
  if (page > 1) params.set("page", page);
  const qs = params.toString();
  return "/settings/audit" + (qs ? "?" + qs : "");
}

// FilterSelect submits an empty value for "any", which Radix cannot hold.
function FilterSelect({ id, name, value, options, any }) {
  const [v, setV] = useState(value || ANY);
  const known = options.some((o) => o.value === v) || v === ANY;
  return (
    <>
      <input type="hidden" name={name} value={v === ANY ? "" : v} />
      <SelectBox
        id={id}
        value={v}
        onValueChange={setV}
        options={[{ value: ANY, label: any }, ...options, ...(known ? [] : [{ value: v, label: v }])]}
      />
    </>
  );
}

function Entry({ e }) {
  const [open, setOpen] = useState(false);
  return (
    <Fragment>
      <TableRow>
        <TableCell className="whitespace-nowrap text-muted-foreground">
          <time dateTime={e.createdAt} title={e.createdAt}>
            {new Date(e.createdAt).toLocaleString()}
          </time>
        </TableCell>
        <TableCell>
          <div className="max-w-[14rem] font-medium [overflow-wrap:anywhere]">{e.actorName || "—"}</div>
          <div className="text-[11px] text-muted-foreground">{ACTOR_LABELS[e.actorType] || e.actorType}</div>
        </TableCell>
        <TableCell className="max-w-xs">
          <div className="text-sm font-medium">{e.action || "unknown route"}</div>
          <div className="truncate font-mono text-[11px] text-muted-foreground" title={e.path}>
            {e.method} {e.path}
          </div>
        </TableCell>
        <TableCell>
          {e.resourceType ? (
            <>
              <div>{e.resourceType}</div>
              <div className="max-w-56 truncate font-mono text-[11px] text-muted-foreground" title={e.resourceID}>
                {e.resourceID}
              </div>
            </>
          ) : (
            "—"
          )}
        </TableCell>
        <TableCell>
          <Badge tone={statusTone(e.status)}>{e.status}</Badge>
        </TableCell>
        <TableCell className="text-right">
          <Button
            variant="ghost"
            size="icon-xs"
            aria-expanded={open}
            aria-label={open ? "Hide details" : "Show details"}
            onClick={() => setOpen(!open)}
          >
            <ChevronDown className={open ? "rotate-180 transition-transform" : "transition-transform"} />
          </Button>
        </TableCell>
      </TableRow>
      {open ? (
        <TableRow className="bg-muted/30 hover:bg-muted/30">
          <TableCell colSpan={6} className="whitespace-normal">
            <div className="grid gap-3 py-1 md:grid-cols-[280px_minmax(0,1fr)]">
              <dl className="grid content-start gap-2 text-xs">
                <div>
                  <dt className="text-muted-foreground">IP address</dt>
                  <dd className="font-mono">{e.ip || "—"}</dd>
                </div>
                <div>
                  <dt className="text-muted-foreground">User agent</dt>
                  <dd className="break-words">{e.userAgent || "—"}</dd>
                </div>
              </dl>
              <PreBlock className="max-h-72 text-xs">{JSON.stringify(e.metadata, null, 2)}</PreBlock>
            </div>
          </TableCell>
        </TableRow>
      ) : null}
    </Fragment>
  );
}

export function AuditPage({ entries = [], total = 0, page = 1, pages = 1, filters = {} }) {
  const filtered = Object.values(filters).some(Boolean);
  return (
    <Layout>
      <Section
        title="Audit log"
        description="Every change made through the UI and the API, allowed or rejected. Secret values are never recorded."
      >
        <form
          method="get"
          action="/settings/audit"
          className="mb-4 grid gap-3 sm:grid-cols-2 lg:grid-cols-[1fr_140px_1.3fr_190px_auto] lg:items-end"
        >
          <Field label="Actor" htmlFor="f-actor">
            <Input id="f-actor" name="actor" defaultValue={filters.actor} placeholder="username or type" />
          </Field>
          <Field label="Method" htmlFor="f-method">
            <FilterSelect
              id="f-method"
              name="method"
              value={filters.method}
              any="Any"
              options={METHODS.map((m) => ({ value: m, label: m }))}
            />
          </Field>
          <Field label="Path or action" htmlFor="f-q">
            <Input id="f-q" name="q" defaultValue={filters.q} placeholder="variable.set, /workspaces/acme" />
          </Field>
          <Field label="Status" htmlFor="f-status">
            <FilterSelect id="f-status" name="status" value={filters.status} any="Any" options={STATUSES} />
          </Field>
          <div className="flex gap-2">
            <Button type="submit">Filter</Button>
            {filtered ? (
              <ButtonLink href="/settings/audit" variant="ghost">
                Clear
              </ButtonLink>
            ) : null}
          </div>
        </form>

        {entries.length === 0 ? (
          <Empty icon={ScrollText}>
            {filtered ? "No entries match these filters." : "Nothing has been changed yet."}
          </Empty>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>when</TableHead>
                <TableHead>actor</TableHead>
                <TableHead>action</TableHead>
                <TableHead>resource</TableHead>
                <TableHead>status</TableHead>
                <TableHead className="w-10" />
              </TableRow>
            </TableHeader>
            <TableBody>
              {entries.map((e) => (
                <Entry key={e.id} e={e} />
              ))}
            </TableBody>
          </Table>
        )}

        <div className="mt-4 flex items-center justify-between gap-3 text-xs text-muted-foreground">
          <span>
            {total} {total === 1 ? "entry" : "entries"} · page {page} of {pages}
          </span>
          <div className="flex gap-2">
            {page > 1 ? (
              <ButtonLink href={pageURL(filters, page - 1)} variant="outline" size="sm">
                <ChevronLeft />
                Newer
              </ButtonLink>
            ) : null}
            {page < pages ? (
              <ButtonLink href={pageURL(filters, page + 1)} variant="outline" size="sm">
                Older
                <ChevronRight />
              </ButtonLink>
            ) : null}
          </div>
        </div>
      </Section>
    </Layout>
  );
}
