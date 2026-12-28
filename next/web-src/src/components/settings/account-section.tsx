"use client";

import * as React from "react";

import { KeyRoundIcon, LogOutIcon, UserRoundIcon } from "lucide-react";

import { ChangePasswordDialog } from "@/components/shell/change-password-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { t } from "@/i18n";
import { signOut } from "@/lib/api-fetch";
import { formatShortDateTime } from "@/lib/format";
import type { AuthMe } from "@/lib/types";

export function AccountSection({ me }: { me?: AuthMe }) {
  const [pwdOpen, setPwdOpen] = React.useState(false);

  return (
    <div className="grid gap-4">
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <UserRoundIcon className="text-muted-foreground size-4" aria-hidden="true" />
            {t("Account & session")}
          </CardTitle>
          <CardDescription>{t("Manage your administrator credentials and active browser session.")}</CardDescription>
        </CardHeader>
        <CardContent className="grid gap-4">
          <div className="grid gap-2 text-sm">
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Username")}</span>
              <span className="font-mono font-medium">{me?.username ?? "admin"}</span>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Role")}</span>
              <Badge variant="secondary">{me?.role ?? "admin"}</Badge>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Session expires")}</span>
              <span className="font-mono text-xs">
                {me?.expires_at ? formatShortDateTime(me.expires_at, { year: true }) : "—"}
              </span>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2 pt-1">
            <Button type="button" variant="outline" onClick={() => setPwdOpen(true)}>
              <KeyRoundIcon />
              {t("Change password")}
            </Button>
            <Button type="button" variant="destructive" onClick={() => void signOut()}>
              <LogOutIcon />
              {t("Sign out")}
            </Button>
          </div>
        </CardContent>
      </Card>

      <ChangePasswordDialog open={pwdOpen} onOpenChange={setPwdOpen} />
    </div>
  );
}
