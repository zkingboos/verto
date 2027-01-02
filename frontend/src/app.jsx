import { createRoot } from "react-dom/client";
import { createInertiaApp } from "@inertiajs/react";
import "./app.css";

import * as Workspaces from "./pages/workspaces";
import * as Environments from "./pages/environments";
import * as Deploys from "./pages/deploys";
import * as Clusters from "./pages/clusters";
import * as Settings from "./pages/settings";
import * as Services from "./pages/services";
import * as Browsers from "./pages/browsers";
import * as Tokens from "./pages/tokens";
import * as Auth from "./pages/auth";

const pages = {
  ...Auth,
  ...Workspaces,
  ...Environments,
  ...Deploys,
  ...Clusters,
  ...Settings,
  ...Services,
  ...Browsers,
  ...Tokens,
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
    createRoot(el).render(<App {...props} />);
  },
  progress: { color: "#f6821f" },
});
