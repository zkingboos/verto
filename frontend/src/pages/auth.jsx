import { Head } from "@inertiajs/react";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { ErrBanner, GitHubMark, LogoMark } from "../components";

export function LoginPage({ errorMessage = "", authURL = "/auth/github" }) {
  return (
    <div className="relative flex min-h-screen items-center justify-center overflow-hidden bg-background bg-grid p-6">
      <Head title="Sign in" />
      <div
        aria-hidden="true"
        className="pointer-events-none absolute -top-48 left-1/2 h-[480px] w-[720px] -translate-x-1/2 rounded-full bg-primary/15 blur-3xl"
      />
      <Card className="relative w-full max-w-sm gap-6 py-6 shadow-lg ring-border/80">
        <CardHeader className="gap-4 px-6">
          <div className="flex items-center gap-2.5">
            <LogoMark />
            <span className="text-base font-semibold tracking-tight">Verto</span>
          </div>
          <div className="grid gap-1.5">
            <CardTitle className="text-xl font-semibold tracking-tight">Sign in to Verto</CardTitle>
            <CardDescription>
              Use your GitHub account to continue. Access is restricted to members of the configured
              organizations.
            </CardDescription>
          </div>
        </CardHeader>
        <CardContent className="grid gap-4 px-6">
          {errorMessage ? <ErrBanner>{errorMessage}</ErrBanner> : null}
          <Button asChild size="lg" className="w-full">
            <a href={authURL}>
              <GitHubMark />
              Sign in with GitHub
            </a>
          </Button>
          <p className="text-center text-xs text-muted-foreground">
            lightweight deploy · central + agent
          </p>
        </CardContent>
      </Card>
    </div>
  );
}
