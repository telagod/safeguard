import type { ReactNode } from "react";

import { AppShell } from "@/components/shell/app-shell";
import { WorkspaceProvider } from "@/components/shell/workspace-provider";

export default function MainLayout({ children }: Readonly<{ children: ReactNode }>) {
  return (
    <WorkspaceProvider>
      <AppShell>{children}</AppShell>
    </WorkspaceProvider>
  );
}
