import { useState } from "react";
import { KeyRound, Plus, TriangleAlert } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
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

export function TokensPage({ wsName, appName, tokens = [] }) {
  const base = "/workspaces/" + wsName + "/apps/" + appName;
  return (
    <Layout>
      <PageBreadcrumb
        items={[
          { label: wsName, href: "/workspaces/" + wsName },
          { label: appName, href: base },
        ]}
        current="Deploy tokens"
      />
      <Card>
        <CardHeader>
          <CardTitle>Deploy tokens</CardTitle>
          <CardDescription>
            Tokens authorize deploys for this project; only the hash prefix is shown.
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
