import { t } from "@/i18n";

import packageJson from "../../package.json";

const currentYear = new Date().getFullYear();

export const APP_CONFIG = {
  name: "SAFEGUARD",
  version: packageJson.version,
  copyright: `© ${currentYear}, SAFEGUARD.`,
  meta: {
    title: t("SAFEGUARD — Autonomous Penetration Testing Console"),
    description: t("Console for the LLM-driven autonomous penetration testing system"),
  },
};
