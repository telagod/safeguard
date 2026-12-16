"use client";

import { useEffect } from "react";

import { toast } from "sonner";

import { t } from "@/i18n";

let updateToastShown = false;

/**
 * Registers the app-shell service worker in production and surfaces the
 * online/offline and update-ready states as compact toasts.
 */
export function ServiceWorkerRegister() {
  useEffect(() => {
    const onOnline = () => toast.success(t("Back online"));
    const onOffline = () => toast.error(t("You are offline"));
    window.addEventListener("online", onOnline);
    window.addEventListener("offline", onOffline);

    const swSupported = typeof navigator !== "undefined" && "serviceWorker" in navigator;
    if (process.env.NODE_ENV !== "production" || !swSupported) {
      return () => {
        window.removeEventListener("online", onOnline);
        window.removeEventListener("offline", onOffline);
      };
    }

    let reloadOnControllerChange = false;

    const showUpdate = (registration: ServiceWorkerRegistration) => {
      if (updateToastShown) return;
      updateToastShown = true;
      toast(t("A new version is available"), {
        duration: Number.POSITIVE_INFINITY,
        action: {
          label: t("Reload"),
          onClick: () => {
            reloadOnControllerChange = true;
            registration.waiting?.postMessage({ type: "SKIP_WAITING" });
            if (!registration.waiting) window.location.reload();
          },
        },
      });
    };

    const register = () => {
      navigator.serviceWorker
        .register("/sw.js", { scope: "/" })
        .then((registration) => {
          if (registration.waiting && navigator.serviceWorker.controller) {
            showUpdate(registration);
          }
          registration.addEventListener("updatefound", () => {
            const installing = registration.installing;
            if (!installing) return;
            installing.addEventListener("statechange", () => {
              if (installing.state === "installed" && navigator.serviceWorker.controller) {
                showUpdate(registration);
              }
            });
          });
          if (document.visibilityState === "visible") void registration.update().catch(() => undefined);
        })
        .catch(() => undefined);
    };

    const onControllerChange = () => {
      if (!reloadOnControllerChange) return;
      reloadOnControllerChange = false;
      window.location.reload();
    };

    navigator.serviceWorker.addEventListener("controllerchange", onControllerChange);
    if (document.readyState === "complete") {
      register();
    } else {
      window.addEventListener("load", register, { once: true });
    }

    return () => {
      window.removeEventListener("online", onOnline);
      window.removeEventListener("offline", onOffline);
      navigator.serviceWorker.removeEventListener("controllerchange", onControllerChange);
    };
  }, []);

  return null;
}
