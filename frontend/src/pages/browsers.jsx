import { Link } from "@inertiajs/react";
import { ChevronLeft, ChevronRight, Database, Play } from "lucide-react";

import { Badge as UIBadge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";
import {
  Actions,
  Badge,
  ButtonLink,
  Code,
  Empty,
  ErrBanner,
  Field,
  Layout,
  PageBreadcrumb,
  PreBlock,
  Section,
  Sub,
} from "../components";

function EnvCrumb({ v, label }) {
  return (
    <PageBreadcrumb
      items={[
        { label: v.Workspace, href: "/workspaces/" + v.Workspace },
        { label: v.App, href: "/workspaces/" + v.Workspace + "/apps/" + v.App },
        {
          label: v.Env,
          href: "/workspaces/" + v.Workspace + "/apps/" + v.App + "/environments/" + v.Env,
        },
      ]}
      current={label}
    />
  );
}

export function SQLBrowsePage({ v }) {
  const columns = v.Columns || [];
  const rows = v.Rows || [];
  return (
    <Layout>
      <EnvCrumb v={v} label={"PostgreSQL · " + v.Resource} />
      <div className="space-y-4">
        <Section
          title={
            <span className="flex flex-wrap items-center gap-2">
              PostgreSQL console
              <Badge variant="outline" className="font-mono text-[11px]">
                role {v.Resource}
              </Badge>
            </span>
          }
          description="Runs as this environment's own role and database, never the admin user."
        >
          <form method="post" action={v.BrowseBase} className="grid gap-3">
            <Field label="SQL" htmlFor="query">
              <Textarea
                id="query"
                name="query"
                rows="8"
                spellCheck="false"
                defaultValue={v.Query}
                className="min-h-40 font-mono text-xs leading-relaxed"
              />
            </Field>
            <Actions>
              <Button type="submit" size="sm">
                <Play />
                Run query
              </Button>
            </Actions>
          </form>
        </Section>

        {v.Error ? <ErrBanner>{v.Error}</ErrBanner> : null}

        {v.Executed && !v.Error ? (
          <Section
            title={
              <span className="flex flex-wrap items-center gap-2">
                Result
                <UIBadge variant="outline" className="font-mono text-[11px]">
                  {v.CommandTag}
                </UIBadge>
              </span>
            }
          >
            {columns.length === 0 ? (
              <Sub>Statement executed; no result rows.</Sub>
            ) : (
              <>
                <Table>
                  <TableHeader>
                    <TableRow>
                      {columns.map((col, i) => (
                        <TableHead key={i}>{col}</TableHead>
                      ))}
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {rows.map((row, ri) => (
                      <TableRow key={ri}>
                        {row.map((cell, ci) => (
                          <TableCell key={ci} className="font-mono text-xs">
                            {cell}
                          </TableCell>
                        ))}
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
                {v.Truncated ? (
                  <div className="mt-2">
                    <Sub>Showing the first 200 rows.</Sub>
                  </div>
                ) : null}
              </>
            )}
          </Section>
        ) : null}
      </div>
    </Layout>
  );
}

export function RedisBrowsePage({ v }) {
  const keys = v.Keys || [];
  const entries = v.Entries || [];
  return (
    <Layout>
      <EnvCrumb v={v} label={"Redis · " + v.Resource} />
      <div className="space-y-4">
        <Section
          title={
            <span className="flex flex-wrap items-center gap-2">
              Redis keys
              <Badge variant="outline" className="font-mono text-[11px]">
                user {v.Resource}
              </Badge>
            </span>
          }
          description="Scans only keys inside this environment's ACL prefix."
        >
          <form
            method="get"
            action={v.BrowseBase}
            className="flex flex-col gap-3 sm:flex-row sm:items-end"
          >
            <Field label="Match pattern" htmlFor="pattern" className="flex-1">
              <Input id="pattern" name="pattern" defaultValue={v.Pattern} />
            </Field>
            <Button type="submit" variant="outline" size="sm">
              Scan
            </Button>
          </form>

          {v.Error ? (
            <div className="mt-4">
              <ErrBanner>{v.Error}</ErrBanner>
            </div>
          ) : null}

          {keys.length > 0 ? (
            <Table className="mt-4">
              <TableHeader>
                <TableRow>
                  <TableHead>key</TableHead>
                  <TableHead>type</TableHead>
                  <TableHead>ttl</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {keys.map((k, i) => (
                  <TableRow key={i}>
                    <TableCell>
                      <Link
                        href={k.URL}
                        className="inline-flex text-primary underline-offset-4 hover:underline"
                      >
                        <Code>{k.Key}</Code>
                      </Link>
                    </TableCell>
                    <TableCell>
                      <Badge variant="outline" className="font-mono text-[11px]">
                        {k.Type}
                      </Badge>
                    </TableCell>
                    <TableCell className="font-mono text-xs text-muted-foreground">
                      {k.TTL}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          ) : !v.Error ? (
            <div className="mt-4">
              <Sub>no keys matched</Sub>
            </div>
          ) : null}

          {v.HasNext ? (
            <Actions className="mt-4">
              <ButtonLink href={v.NextURL} variant="outline" size="sm">
                Next page (cursor {v.NextCursor})
                <ChevronRight />
              </ButtonLink>
            </Actions>
          ) : null}
        </Section>

        {v.Selected ? (
          <Section
            title={
              <span className="flex flex-wrap items-center gap-2">
                Key <Code>{v.Selected}</Code>
                <Badge variant="outline" className="font-mono text-[11px]">
                  {v.ValueType}
                </Badge>
                <Badge variant="outline" className="font-mono text-[11px]">
                  ttl {v.ValueTTL}
                </Badge>
              </span>
            }
          >
            {v.ValueError ? (
              <ErrBanner>{v.ValueError}</ErrBanner>
            ) : (
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>field</TableHead>
                    <TableHead>value</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {entries.map((e, i) => (
                    <TableRow key={i}>
                      <TableCell>{e.Field}</TableCell>
                      <TableCell>
                        <Code>{e.Value}</Code>
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            )}
          </Section>
        ) : null}
      </div>
    </Layout>
  );
}

export function S3BrowsePage({ v }) {
  const objects = v.Objects || [];
  return (
    <Layout>
      <EnvCrumb v={v} label={"S3 · " + v.Bucket} />
      <div className="space-y-4">
        <Section
          title={
            <span className="flex flex-wrap items-center gap-2">
              Bucket objects
              <Badge variant="outline" className="font-mono text-[11px]">
                bucket {v.Bucket}
              </Badge>
            </span>
          }
          description="Lists objects with this environment's scoped S3 key."
        >
          <form
            method="get"
            action={v.BrowseBase}
            className="flex flex-col gap-3 sm:flex-row sm:items-end"
          >
            <Field label="Prefix" htmlFor="prefix" className="flex-1">
              <Input id="prefix" name="prefix" defaultValue={v.Prefix} />
            </Field>
            <Button type="submit" variant="outline" size="sm">
              List
            </Button>
          </form>

          {v.Error ? (
            <div className="mt-4">
              <ErrBanner>{v.Error}</ErrBanner>
            </div>
          ) : null}

          {objects.length > 0 ? (
            <Table className="mt-4">
              <TableHeader>
                <TableRow>
                  <TableHead>key</TableHead>
                  <TableHead>size</TableHead>
                  <TableHead>modified</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {objects.map((o, i) => (
                  <TableRow key={i}>
                    <TableCell>
                      <Link
                        href={o.URL}
                        className="inline-flex text-primary underline-offset-4 hover:underline"
                      >
                        <Code>{o.Key}</Code>
                      </Link>
                    </TableCell>
                    <TableCell className="font-mono text-xs">{o.Size}</TableCell>
                    <TableCell className="text-muted-foreground">{o.LastModified}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          ) : !v.Error ? (
            <div className="mt-4">
              <Sub>no objects matched</Sub>
            </div>
          ) : null}
        </Section>

        {v.Key ? (
          <Section
            title={
              <span className="flex flex-wrap items-center gap-2">
                Object <Code>{v.Key}</Code>
                <Badge variant="outline" className="font-mono text-[11px]">
                  {v.ContentType}
                </Badge>
                <Badge variant="outline" className="font-mono text-[11px]">
                  {v.Size}
                </Badge>
              </span>
            }
          >
            {v.PreviewError ? (
              <ErrBanner>{v.PreviewError}</ErrBanner>
            ) : v.HasPreview ? (
              <div className="grid gap-2">
                {v.Binary ? <Sub>Binary object — showing a hex preview.</Sub> : null}
                <PreBlock>{v.Preview}</PreBlock>
                {v.Truncated ? <Sub>Preview truncated to 64 KiB.</Sub> : null}
              </div>
            ) : null}
          </Section>
        ) : null}
      </div>
    </Layout>
  );
}

export function MetricDetailPage({ v }) {
  const stats = [
    ["latest", v.Latest],
    ["min", v.Min],
    ["max", v.Max],
    ["avg", v.Avg],
    ["samples", v.Count],
  ];
  return (
    <Layout>
      <PageBreadcrumb
        items={[
          { label: v.Workspace, href: "/workspaces/" + v.Workspace },
          { label: v.App, href: "/workspaces/" + v.Workspace + "/apps/" + v.App },
          { label: v.Env, href: v.BackURL },
        ]}
        current={v.Title}
      />
      <div className="space-y-4">
        <Section
          title={
            <span className="flex flex-wrap items-center gap-2">
              {v.Title}
              <Badge variant="outline" className="font-mono text-[11px]">
                {v.Unit}
              </Badge>
              <Badge variant="outline" className="font-mono text-[11px]">
                {v.RangeLabel}
              </Badge>
            </span>
          }
        >
          <div className="grid gap-4">
            {v.HasData ? (
              <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-5">
                {stats.map(([label, value]) => (
                  <div key={label} className="rounded-lg border bg-muted/30 px-3 py-2">
                    <div className="text-[10px] font-medium tracking-wider text-muted-foreground uppercase">
                      {label}
                    </div>
                    <div
                      className={cn(
                        "mt-0.5 font-mono text-sm font-medium",
                        label === "latest" ? "text-primary" : "text-foreground",
                      )}
                    >
                      {value}
                      {label !== "samples" ? (
                        <span className="ml-1 text-[11px] font-normal text-muted-foreground">
                          {v.Unit}
                        </span>
                      ) : null}
                    </div>
                  </div>
                ))}
              </div>
            ) : null}
            <Actions>
              {(v.Ranges || []).map((rg) => (
                <ButtonLink
                  key={rg.Key}
                  href={rg.URL}
                  variant={rg.Active ? "default" : "outline"}
                  size="sm"
                >
                  {rg.Label}
                </ButtonLink>
              ))}
              <ButtonLink href={v.BackURL} variant="ghost" size="sm">
                <ChevronLeft />
                Back to {v.Env}
              </ButtonLink>
            </Actions>
          </div>
        </Section>

        <Section>
          {v.Error ? (
            <ErrBanner>{v.Error}</ErrBanner>
          ) : v.NoData || !v.HasData ? (
            <Empty icon={Database}>No data in the last {v.RangeLabel}.</Empty>
          ) : (
            <>
              <div className="rounded-lg border bg-muted/20 p-2">
                <svg
                  viewBox="0 0 720 220"
                  width="100%"
                  height="260"
                  preserveAspectRatio="none"
                  role="img"
                  aria-label={v.Title + " chart"}
                  className="overflow-visible"
                >
                  {[55, 110, 165].map((y) => (
                    <line key={y} x1="0" y1={y} x2="720" y2={y} stroke="var(--border)" strokeWidth="1" />
                  ))}
                  <polyline
                    fill="none"
                    stroke="var(--primary)"
                    strokeWidth="2.5"
                    strokeLinejoin="round"
                    strokeLinecap="round"
                    points={v.Points}
                  />
                  <text
                    x="6"
                    y={v.MaxY}
                    fontSize="12"
                    fontFamily="var(--font-mono)"
                    fill="var(--muted-foreground)"
                  >
                    max {v.Max}
                  </text>
                  <text
                    x="6"
                    y={v.MinY}
                    fontSize="12"
                    fontFamily="var(--font-mono)"
                    fill="var(--muted-foreground)"
                  >
                    min {v.Min}
                  </text>
                </svg>
              </div>
              <div className="mt-3">
                <Sub>
                  min <b className="text-foreground">{v.Min}</b> {v.Unit} · max{" "}
                  <b className="text-foreground">{v.Max}</b> {v.Unit} · avg{" "}
                  <b className="text-foreground">{v.Avg}</b> {v.Unit} · latest{" "}
                  <b className="text-foreground">{v.Latest}</b> {v.Unit}
                </Sub>
              </div>
            </>
          )}
          <div className="mt-3">
            <Sub>
              PromQL <Code>{v.PromQL}</Code>
            </Sub>
          </div>
        </Section>
      </div>
    </Layout>
  );
}
