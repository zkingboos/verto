import { createRoot } from "react-dom/client";
import { createInertiaApp } from "@inertiajs/react";
import "./app.css";
import { Toaster } from "@/components/ui/toast";
import { installFormToasts } from "@/lib/forms";

import * as Workspaces from "./pages/workspaces";
import * as Environments from "./pages/environments";
import * as Deploys from "./pages/deploys";
import * as Clusters from "./pages/clusters";
import * as Settings from "./pages/settings";
import * as Services from "./pages/services";
import * as Browsers from "./pages/browsers";
import * as Tokens from "./pages/tokens";
import * as Auth from "./pages/auth";
import * as Onboarding from "./pages/onboarding";
import * as Users from "./pages/users";
import * as Audit from "./pages/audit";
import { ForbiddenPage } from "./components";
import * as Backups from "./pages/backups";

const pages = {
  ...Auth,
  ...Onboarding,
  ...Users,
  ...Audit,
  ForbiddenPage,
  ...Workspaces,
  ...Environments,
  ...Deploys,
  ...Clusters,
  ...Settings,
  ...Services,
  ...Browsers,
  ...Tokens,
  ...Backups,
};

createInertiaApp({
  title: (title) => (title ? `${title} · Verto` : "Verto"),
  resolve: (name) => {
    const page = pages[name];
    if (!page) {
      throw new Error(`Unknown Inertia page: ${name}`);
    }
    return page;
  },
  setup({ el, App, props }) {
    installFormToasts();
    createRoot(el).render(
      <>
        <App {...props} />
        <Toaster />
      </>,
    );
  },
  progress: { color: "#f6821f" },
});
