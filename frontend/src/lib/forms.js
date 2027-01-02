import { router } from "@inertiajs/react";

import { toast } from "@/components/ui/toast";
import { validateAvatarFile } from "@/lib/avatar";

// Forms keep plain method="post" markup (so they work without JS), but with
// JS they are submitted through Inertia. A failed request therefore surfaces
// as a toast instead of navigating the browser to a plain-text error page.

// Extracts a human-readable message from an error response body, which the
// server sends as {"error": "..."} (see internal/web/errors_json.go) but which
// may also be plain text, HTML or empty when it comes from a proxy.
export function errorMessageFrom(response) {
  let data = response?.data;
  if (typeof data === "string") {
    try {
      data = JSON.parse(data);
    } catch {
      /* not JSON */
    }
  }
  if (data && typeof data === "object") {
    if (typeof data.error === "string" && data.error) return data.error;
    if (typeof data.message === "string" && data.message) return data.message;
  }
  if (typeof data === "string" && data && !/^\s*</.test(data)) return data.trim().slice(0, 300);
  const status = response?.status;
  if (status === 413) return "Request is too large.";
  if (status === 401 || status === 403) return "You are not allowed to do that.";
  if (status === 404) return "Not found.";
  return status ? `Request failed (${status}).` : "Request failed.";
}

let installed = false;

export function installFormToasts() {
  if (installed || typeof document === "undefined") return;
  installed = true;

  document.addEventListener("inertia:httpException", (e) => {
    const response = e.detail?.response;
    let data = response?.data;
    if (typeof data === "string") {
      try {
        data = JSON.parse(data);
      } catch {
        /* not JSON */
      }
    }
    // An Inertia page returned with an error status (e.g. the 403 page):
    // let it render, unless it only carries an error message to toast.
    if (data && typeof data === "object" && data.component) {
      const message = data.props?.errorMessage;
      if (message) {
        e.preventDefault();
        toast.error(message);
      }
      return;
    }
    e.preventDefault();
    toast.error(errorMessageFrom(response));
  });
  document.addEventListener("inertia:networkError", (e) => {
    e.preventDefault();
    toast.error("Network error. Check your connection and try again.");
  });

  document.addEventListener("submit", async (e) => {
    const form = e.target;
    if (e.defaultPrevented || !(form instanceof HTMLFormElement)) return;
    if ((form.getAttribute("method") || "get").toLowerCase() !== "post") return;
    if (form.hasAttribute("data-native")) return;
    if (form.target && form.target !== "_self") return;
    const submitter = e.submitter instanceof HTMLElement ? e.submitter : null;
    const url = new URL(submitter?.getAttribute("formaction") || form.getAttribute("action") || location.href, location.href);
    if (url.origin !== location.origin || url.pathname === "/logout") return;

    e.preventDefault();

    // Validate avatar uploads before anything leaves the browser.
    for (const input of form.querySelectorAll("input[type=file][data-avatar]")) {
      const file = input.files?.[0];
      if (!file) continue;
      const problem = await validateAvatarFile(file);
      if (problem) {
        input.value = "";
        input.dispatchEvent(new Event("change", { bubbles: true }));
        toast.error(problem);
        return;
      }
    }

    router.post(url.pathname + url.search, new FormData(form, submitter), { forceFormData: true });
  });
}
