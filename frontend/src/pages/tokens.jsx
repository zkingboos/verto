import { useState } from "react";
import { Check, Copy, KeyRound, Plus, ShieldCheck, TriangleAlert } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import {
  Actions,
  Badge,
  ButtonLink,
  Code,
  Empty,
  Field,
  Layout,
  PageBreadcrumb,
  PreBlock,
} from "../components";

export function NewTokenForm({ wsName, appName, envs = [] }) {
  const [scope, setScope] = useState("all");
  return (
    <Layout>
      <PageBreadcrumb
        items={[
          { label: wsName, href: "/workspaces/" + wsName },
          { label: appName, href: "/workspaces/" + wsName + "/apps/" + appName },
        ]}
        current="New deploy token"
      />
      <Card className="max-w-lg">
        <CardHeader>
          <CardTitle>Create deploy token</CardTitle>
          <CardDescription>
            Scoped tokens authenticate deploy requests for this project.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form
            method="post"
            action={"/workspaces/" + wsName + "/apps/" + appName + "/tokens"}
            className="grid gap-4"
          >
            <Field label="Scope" htmlFor="environment_id">
              <Select value={scope} onValueChange={setScope}>
                <SelectTrigger id="environment_id" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent position="popper">
                  <SelectItem value="all">all environments of this app</SelectItem>
                  {envs.map((env) => (
                    <SelectItem key={env.ID} value={env.ID}>
                      {env.Name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <input type="hidden" name="environment_id" value={scope === "all" ? "" : scope} />
            </Field>
            <Actions>
              <Button type="submit">
                <KeyRound />
                Generate token
              </Button>
            </Actions>
          </form>
        </CardContent>
      </Card>
    </Layout>
  );
}

export function TokensPage({
  wsName,
  appName,
  appRepo = "",
  tokens = [],
  oidcPolicies = [],
  envs = [],
}) {
  const base = "/workspaces/" + wsName + "/apps/" + appName;
  const [oidcScope, setOidcScope] = useState("all");
  const [copied, setCopied] = useState(false);

  const sampleEnv = envs.length > 0 ? envs[0].Name : "staging";
  const workflowSnippet = [
    "deploy:",
    "  runs-on: ubuntu-latest",
    "  permissions:",
    "    contents: read",
    "    id-token: write",
    "  steps:",
    "    - uses: zkingboos/verto@main",
    "      with:",
    "        central: https://verto.acme.example.com",
    "        # environment: " + sampleEnv + "  # optional when environment has a bound branch",
  ].join("\n");

  const copySnippet = () => {
    if (navigator?.clipboard?.writeText) {
      navigator.clipboard.writeText(workflowSnippet).then(() => {
        setCopied(true);
        setTimeout(() => setCopied(false), 1800);
      });
    }
  };

  return (
    <Layout>
      <PageBreadcrumb
        items={[
          { label: wsName, href: "/workspaces/" + wsName },
          { label: appName, href: base },
        ]}
        current="Deploy tokens"
      />

      <div className="grid gap-5">
        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2">
              <ShieldCheck className="size-4 text-primary" />
              GitHub Actions OIDC (keyless)
            </CardTitle>
            <CardDescription>
              Trust short-lived GitHub Actions OIDC tokens from a repository without storing static
              deploy secrets.
            </CardDescription>
          </CardHeader>
          <CardContent className="grid gap-5">
            {oidcPolicies.length === 0 ? (
              <Empty icon={ShieldCheck}>No OIDC trust rules yet.</Empty>
            ) : (
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>repository</TableHead>
                    <TableHead>scope</TableHead>
                    <TableHead>ref pattern</TableHead>
                    <TableHead>github env</TableHead>
                    <TableHead>actor</TableHead>
                    <TableHead>created</TableHead>
                    <TableHead>status</TableHead>
                    <TableHead className="w-24" />
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {oidcPolicies.map((p) => (
                    <TableRow key={p.ID}>
                      <TableCell>
                        <Code>{p.Repository}</Code>
                      </TableCell>
                      <TableCell>{p.Scope}</TableCell>
                      <TableCell className="font-mono text-xs text-muted-foreground">
                        {p.RefPattern || "any"}
                      </TableCell>
                      <TableCell className="font-mono text-xs text-muted-foreground">
                        {p.GitHubEnvironment || "any"}
                      </TableCell>
                      <TableCell className="font-mono text-xs text-muted-foreground">
                        {p.Actor || "any"}
                      </TableCell>
                      <TableCell className="text-muted-foreground">{p.Created}</TableCell>
                      <TableCell>
                        {p.Revoked ? <Badge>revoked</Badge> : <Badge tone="ok">active</Badge>}
                      </TableCell>
                      <TableCell className="text-right">
                        {!p.Revoked ? (
                          <form method="post" action={base + "/oidc/" + p.ID + "/revoke"}>
                            <Button type="submit" variant="outline" size="xs">
                              Revoke
                            </Button>
                          </form>
                        ) : null}
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            )}

            <form
              method="post"
              action={base + "/oidc"}
              className="grid gap-4 rounded-lg border bg-muted/20 p-4"
            >
              <div className="text-sm font-medium">Add OIDC trust rule</div>
              <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <Field
                  label="GitHub repository"
                  htmlFor="oidc_repository"
                  hint="Required owner/repo (e.g. acme/api)."
                >
                  <Input
                    id="oidc_repository"
                    name="repository"
                    required
                    defaultValue={appRepo}
                    placeholder="acme/api"
                    autoComplete="off"
                  />
                </Field>
                <Field label="Verto environment scope" htmlFor="oidc_environment_id">
                  <Select value={oidcScope} onValueChange={setOidcScope}>
                    <SelectTrigger id="oidc_environment_id" className="w-full">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent position="popper">
                      <SelectItem value="all">all environments of this app</SelectItem>
                      {envs.map((env) => (
                        <SelectItem key={env.ID} value={env.ID}>
                          {env.Name}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                  <input
                    type="hidden"
                    name="environment_id"
                    value={oidcScope === "all" ? "" : oidcScope}
                  />
                </Field>
                <Field
                  label="Ref pattern (optional)"
                  htmlFor="oidc_ref_pattern"
                  hint="Glob matched against ref (e.g. refs/heads/main, refs/tags/v*)."
                >
                  <Input
                    id="oidc_ref_pattern"
                    name="ref_pattern"
                    placeholder="refs/heads/main"
                    autoComplete="off"
                  />
                </Field>
                <Field
                  label="GitHub environment (optional)"
                  htmlFor="oidc_github_environment"
                  hint="Match the job's GitHub Actions environment claim."
                >
                  <Input
                    id="oidc_github_environment"
                    name="github_environment"
                    placeholder="production"
                    autoComplete="off"
                  />
                </Field>
                <Field
                  label="Actor (optional)"
                  htmlFor="oidc_actor"
                  hint="Restrict to a specific GitHub username."
                >
                  <Input
                    id="oidc_actor"
                    name="actor"
                    placeholder="octocat"
                    autoComplete="off"
                  />
                </Field>
              </div>
              <Actions>
                <Button type="submit" size="sm">
                  <Plus />
                  Add trust rule
                </Button>
              </Actions>
            </form>

            <div className="grid gap-2">
              <div className="flex items-center justify-between gap-2">
                <div className="text-xs font-medium text-muted-foreground">
                  GitHub Actions workflow snippet (keyless)
                </div>
                <Button type="button" variant="outline" size="xs" onClick={copySnippet}>
                  {copied ? <Check /> : <Copy />}
                  {copied ? "Copied" : "Copy snippet"}
                </Button>
              </div>
              <PreBlock className="text-[12.5px]">
                <code>{workflowSnippet}</code>
              </PreBlock>
            </div>
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>Static deploy tokens</CardTitle>
            <CardDescription>
              Fallback static tokens authorize deploys for this project; only the hash prefix is
              shown.
            </CardDescription>
          </CardHeader>
          <CardContent className="grid gap-4">
            {tokens.length === 0 ? (
              <Empty icon={KeyRound}>No tokens yet.</Empty>
            ) : (
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>hash (first 12)</TableHead>
                    <TableHead>scope</TableHead>
                    <TableHead>created</TableHead>
                    <TableHead>status</TableHead>
                    <TableHead className="w-24" />
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {tokens.map((t) => (
                    <TableRow key={t.ID}>
                      <TableCell>
                        <Code>{t.HashPrefix}…</Code>
                      </TableCell>
                      <TableCell>{t.Scope}</TableCell>
                      <TableCell className="text-muted-foreground">{t.Created}</TableCell>
                      <TableCell>
                        {t.Revoked ? <Badge>revoked</Badge> : <Badge tone="ok">active</Badge>}
                      </TableCell>
                      <TableCell className="text-right">
                        {!t.Revoked ? (
                          <form method="post" action={base + "/tokens/" + t.ID + "/revoke"}>
                            <Button type="submit" variant="outline" size="xs">
                              Revoke
                            </Button>
                          </form>
                        ) : null}
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            )}
            <Actions>
              <ButtonLink href={base + "/tokens/new"} variant="outline" size="sm">
                <Plus />
                New token
              </ButtonLink>
            </Actions>
          </CardContent>
        </Card>
      </div>
    </Layout>
  );
}

export function SecretPage({ title, secret, backURL, backLabel }) {
  return (
    <Layout>
      <Card className="max-w-xl ring-amber-300">
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-amber-900">
            <TriangleAlert className="size-4 text-amber-600" />
            Copy this now — it will not be shown again
          </CardTitle>
          <CardDescription>
            Only the hash is stored. If you lose it, revoke and generate a new one.
          </CardDescription>
        </CardHeader>
        <CardContent className="grid gap-4">
          <PreBlock className="break-all text-[13px]">
            <code>{secret}</code>
          </PreBlock>
          <Actions>
            <ButtonLink href={backURL}>{backLabel}</ButtonLink>
          </Actions>
        </CardContent>
      </Card>
    </Layout>
  );
}
