import { Head } from "@inertiajs/react";
import { btnBase, btnPrimary, ErrBanner } from "../components";

export function LoginPage({ errorMessage = "", authURL = "/auth/github" }) {
  return (
    <div className="flex min-h-screen items-center justify-center bg-canvas p-6 text-ink">
      <Head title="Sign in" />
      <div className="w-full max-w-md rounded-xl border border-line bg-white p-6 shadow-sm">
        <div className="mb-5 flex items-center gap-2.5">
          <span className="flex h-8 w-8 items-center justify-center rounded-lg bg-brand text-[17px] font-extrabold text-white">
            V
          </span>
          <b className="text-base text-ink">Verto</b>
        </div>
        <h3 className="mb-2 text-lg font-semibold">Sign in to Verto</h3>
        <p className="mb-4 text-sm text-dim">
          Use your GitHub account to continue. Access is restricted to members of the configured
          organizations.
        </p>
        {errorMessage ? <ErrBanner className="mb-3">{errorMessage}</ErrBanner> : null}
        <a className={btnBase + " " + btnPrimary} href={authURL}>
          Sign in with GitHub
        </a>
      </div>
    </div>
  );
}
