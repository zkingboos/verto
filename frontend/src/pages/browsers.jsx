import { Link } from "@inertiajs/react";
import {
  Actions,
  Badge,
  Card,
  Code,
  Crumb,
  Empty,
  ErrBanner,
  Field,
  Layout,
  PreBlock,
  Sub,
  TD,
  TH,
  TRow,
  Table,
  inputClass,
} from "../components";

function EnvCrumb({ v, label }) {
  return (
    <Crumb>
      <Link href={"/workspaces/" + v.Workspace}>‹ {v.Workspace}</Link> /{" "}
      <Link href={"/workspaces/" + v.Workspace + "/apps/" + v.App}>{v.App}</Link> /{" "}
      <Link
        href={
          "/workspaces/" + v.Workspace + "/apps/" + v.App + "/environments/" + v.Env
        }
      >
        {v.Env}
      </Link>{" "}
      / <b>{label}</b>
    </Crumb>
  );
}

export function SQLBrowsePage({ v }) {
  const columns = v.Columns || [];
  const rows = v.Rows || [];
  return (
    <Layout>
      <EnvCrumb v={v} label={"PostgreSQL · " + v.Resource} />
      <Card className="mb-4">
        <h3 className="flex flex-wrap items-center gap-2 text-[15px] font-semibold">
          PostgreSQL console <Badge>role {v.Resource}</Badge>
        </h3>
        <Sub>Runs as this environment&apos;s own role and database, never the admin user.</Sub>
        <form method="post" action={v.BrowseBase} className="mt-2.5">
          <Field label="SQL" htmlFor="query">
            <textarea
              id="query"
              name="query"
              rows="8"
              spellCheck="false"
              defaultValue={v.Query}
              className={inputClass + " font-mono text-xs"}
            />
          </Field>
          <button
            type="submit"
            className="inline-flex items-center justify-center rounded-md border border-brand bg-brand px-2.5 py-1.5 text-xs font-medium text-white transition hover:border-brand-dark hover:bg-brand-dark"
          >
            Run query
          </button>
        </form>
      </Card>
      {v.Error ? (
        <ErrBanner className="mb-4">{v.Error}</ErrBanner>
      ) : null}
      {v.Executed && !v.Error ? (
        <Card>
          <h3 className="flex flex-wrap items-center gap-2 text-[15px] font-semibold">
            Result <Badge>{v.CommandTag}</Badge>
          </h3>
          {columns.length === 0 ? (
            <Sub>Statement executed; no result rows.</Sub>
          ) : (
            <>
              <Table className="mt-2">
                <thead>
                  <tr>
                    {columns.map((col, i) => (
                      <TH key={i}>{col}</TH>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {rows.map((row, ri) => (
                    <TRow key={ri}>
                      {row.map((cell, ci) => (
                        <TD key={ci}>{cell}</TD>
                      ))}
                    </TRow>
                  ))}
                </tbody>
              </Table>
              {v.Truncated ? <Sub>Showing the first 200 rows.</Sub> : null}
            </>
          )}
        </Card>
      ) : null}
    </Layout>
  );
}

export function RedisBrowsePage({ v }) {
  const keys = v.Keys || [];
  const entries = v.Entries || [];
  return (
    <Layout>
      <EnvCrumb v={v} label={"Redis · " + v.Resource} />
      <Card className="mb-4">
        <h3 className="flex flex-wrap items-center gap-2 text-[15px] font-semibold">
          Redis keys <Badge>user {v.Resource}</Badge>
        </h3>
        <Sub>Scans only keys inside this environment&apos;s ACL prefix.</Sub>
        <form
          method="get"
          action={v.BrowseBase}
          className="mt-2.5 flex flex-wrap items-end gap-2"
        >
          <Field label="Match pattern" htmlFor="pattern" className="mb-0 flex-1">
            <input
              id="pattern"
              name="pattern"
              defaultValue={v.Pattern}
              className={inputClass}
            />
          </Field>
          <button
            type="submit"
            className="inline-flex items-center justify-center rounded-md border border-line bg-white px-2.5 py-1.5 text-xs font-medium text-ink transition hover:bg-canvas"
          >
            Scan
          </button>
        </form>
        {v.Error ? (
          <ErrBanner className="mt-2.5">{v.Error}</ErrBanner>
        ) : null}
        {keys.length > 0 ? (
          <Table className="mt-2.5">
            <thead>
              <tr>
                <TH>key</TH>
                <TH>type</TH>
                <TH>ttl</TH>
              </tr>
            </thead>
            <tbody>
              {keys.map((k, i) => (
                <TRow key={i}>
                  <TD>
                    <a href={k.URL} className="text-info hover:underline">
                      <Code>{k.Key}</Code>
                    </a>
                  </TD>
                  <TD>{k.Type}</TD>
                  <TD>{k.TTL}</TD>
                </TRow>
              ))}
            </tbody>
          </Table>
        ) : !v.Error ? (
          <Sub>no keys matched</Sub>
        ) : null}
        {v.HasNext ? (
          <Actions>
            <a
              href={v.NextURL}
              className="inline-flex items-center justify-center rounded-md border border-line bg-white px-2.5 py-1.5 text-xs font-medium text-info transition hover:bg-canvas"
            >
              Next page (cursor {v.NextCursor}) ›
            </a>
          </Actions>
        ) : null}
      </Card>
      {v.Selected ? (
        <Card>
          <h3 className="flex flex-wrap items-center gap-2 text-[15px] font-semibold">
            Key <Code>{v.Selected}</Code> <Badge>{v.ValueType}</Badge>{" "}
            <Badge>ttl {v.ValueTTL}</Badge>
          </h3>
          {v.ValueError ? (
            <ErrBanner className="mt-2.5">{v.ValueError}</ErrBanner>
          ) : (
            <Table className="mt-2">
              <thead>
                <tr>
                  <TH>field</TH>
                  <TH>value</TH>
                </tr>
              </thead>
              <tbody>
                {entries.map((e, i) => (
                  <TRow key={i}>
                    <TD>{e.Field}</TD>
                    <TD>
                      <Code>{e.Value}</Code>
                    </TD>
                  </TRow>
                ))}
              </tbody>
            </Table>
          )}
        </Card>
      ) : null}
    </Layout>
  );
}

export function S3BrowsePage({ v }) {
  const objects = v.Objects || [];
  return (
    <Layout>
      <EnvCrumb v={v} label={"S3 · " + v.Bucket} />
      <Card className="mb-4">
        <h3 className="flex flex-wrap items-center gap-2 text-[15px] font-semibold">
          Bucket objects <Badge>bucket {v.Bucket}</Badge>
        </h3>
        <Sub>Lists objects with this environment&apos;s scoped S3 key.</Sub>
        <form
          method="get"
          action={v.BrowseBase}
          className="mt-2.5 flex flex-wrap items-end gap-2"
        >
          <Field label="Prefix" htmlFor="prefix" className="mb-0 flex-1">
            <input id="prefix" name="prefix" defaultValue={v.Prefix} className={inputClass} />
          </Field>
          <button
            type="submit"
            className="inline-flex items-center justify-center rounded-md border border-line bg-white px-2.5 py-1.5 text-xs font-medium text-ink transition hover:bg-canvas"
          >
            List
          </button>
        </form>
        {v.Error ? <ErrBanner className="mt-2.5">{v.Error}</ErrBanner> : null}
        {objects.length > 0 ? (
          <Table className="mt-2.5">
            <thead>
              <tr>
                <TH>key</TH>
                <TH>size</TH>
                <TH>modified</TH>
              </tr>
            </thead>
            <tbody>
              {objects.map((o, i) => (
                <TRow key={i}>
                  <TD>
                    <a href={o.URL} className="text-info hover:underline">
                      <Code>{o.Key}</Code>
                    </a>
                  </TD>
                  <TD>{o.Size}</TD>
                  <TD>{o.LastModified}</TD>
                </TRow>
              ))}
            </tbody>
          </Table>
        ) : !v.Error ? (
          <Sub>no objects matched</Sub>
        ) : null}
      </Card>
      {v.Key ? (
        <Card>
          <h3 className="flex flex-wrap items-center gap-2 text-[15px] font-semibold">
            Object <Code>{v.Key}</Code> <Badge>{v.ContentType}</Badge> <Badge>{v.Size}</Badge>
          </h3>
          {v.PreviewError ? (
            <ErrBanner className="mt-2.5">{v.PreviewError}</ErrBanner>
          ) : v.HasPreview ? (
            <>
              {v.Binary ? (
                <Sub>Binary object — showing a hex preview.</Sub>
              ) : null}
              <PreBlock className="mt-2">{v.Preview}</PreBlock>
              {v.Truncated ? <Sub>Preview truncated to 64 KiB.</Sub> : null}
            </>
          ) : null}
        </Card>
      ) : null}
    </Layout>
  );
}

export function MetricDetailPage({ v }) {
  return (
    <Layout>
      <Crumb>
        <Link href={"/workspaces/" + v.Workspace}>‹ {v.Workspace}</Link> /{" "}
        <Link href={"/workspaces/" + v.Workspace + "/apps/" + v.App}>{v.App}</Link> /{" "}
        <Link href={v.BackURL}>{v.Env}</Link> / <b>{v.Title}</b>
      </Crumb>
      <Card className="mb-4">
        <h3 className="flex flex-wrap items-center gap-2 text-[15px] font-semibold">
          {v.Title} <Badge>{v.Unit}</Badge> <Badge>{v.RangeLabel}</Badge>
        </h3>
        {v.HasData ? (
          <Sub>
            latest <b className="text-ink">{v.Latest}</b> {v.Unit} · min {v.Min} · max {v.Max} ·
            avg {v.Avg} · {v.Count} samples
          </Sub>
        ) : null}
        <Actions>
          {(v.Ranges || []).map((rg) => (
            <Link
              key={rg.Key}
              href={rg.URL}
              className={
                "inline-flex items-center justify-center rounded-md border px-2.5 py-1.5 text-xs font-medium transition " +
                (rg.Active
                  ? "border-brand bg-brand text-white hover:border-brand-dark hover:bg-brand-dark"
                  : "border-line bg-white text-ink hover:bg-canvas")
              }
            >
              {rg.Label}
            </Link>
          ))}
          <Link
            href={v.BackURL}
            className="inline-flex items-center justify-center rounded-md border border-line bg-white px-2.5 py-1.5 text-xs font-medium text-ink transition hover:bg-canvas"
          >
            ‹ Back to {v.Env}
          </Link>
        </Actions>
      </Card>
      <Card>
        {v.Error ? (
          <ErrBanner>{v.Error}</ErrBanner>
        ) : v.NoData || !v.HasData ? (
          <Empty>No data in the last {v.RangeLabel}.</Empty>
        ) : (
          <>
            <svg
              viewBox="0 0 720 220"
              width="100%"
              height="260"
              preserveAspectRatio="none"
              role="img"
              aria-label={v.Title + " chart"}
            >
              <line x1="0" y1="55" x2="720" y2="55" stroke="#e3e5e8" strokeWidth="1" />
              <line x1="0" y1="110" x2="720" y2="110" stroke="#e3e5e8" strokeWidth="1" />
              <line x1="0" y1="165" x2="720" y2="165" stroke="#e3e5e8" strokeWidth="1" />
              <polyline fill="none" stroke="#f6821f" strokeWidth="2.5" points={v.Points} />
              <text
                x="6"
                y={v.MaxY}
                fontSize="12"
                fontFamily="ui-monospace,monospace"
                fill="#667085"
              >
                max {v.Max}
              </text>
              <text
                x="6"
                y={v.MinY}
                fontSize="12"
                fontFamily="ui-monospace,monospace"
                fill="#667085"
              >
                min {v.Min}
              </text>
            </svg>
            <Sub>
              min <b className="text-ink">{v.Min}</b> {v.Unit} · max{" "}
              <b className="text-ink">{v.Max}</b> {v.Unit} · avg{" "}
              <b className="text-ink">{v.Avg}</b> {v.Unit} · latest{" "}
              <b className="text-ink">{v.Latest}</b> {v.Unit}
            </Sub>
          </>
        )}
        <Sub>
          PromQL <Code>{v.PromQL}</Code>
        </Sub>
      </Card>
    </Layout>
  );
}
