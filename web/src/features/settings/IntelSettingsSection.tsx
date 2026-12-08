import { api } from "../../lib/api";

export interface FofaCredsState {
  email: string;
  key: string;
  configured: boolean;
  reachable: boolean;
}

export interface ShodanCredsState {
  api_key: string;
  base_url: string;
  configured: boolean;
  reachable: boolean;
  api_key_hint: string;
}

export interface ScopeSentryCredsState {
  base_url: string;
  api_key: string;
  configured: boolean;
  api_key_hint: string;
}

export function IntelSettingsSection({
  fofaCreds,
  shodanCreds,
  ssCreds,
  onChangeFofa,
  onChangeShodan,
  onChangeSs,
  onReload,
  notify,
}: {
  fofaCreds: FofaCredsState;
  shodanCreds: ShodanCredsState;
  ssCreds: ScopeSentryCredsState;
  onChangeFofa: React.Dispatch<React.SetStateAction<FofaCredsState>>;
  onChangeShodan: React.Dispatch<React.SetStateAction<ShodanCredsState>>;
  onChangeSs: React.Dispatch<React.SetStateAction<ScopeSentryCredsState>>;
  onReload: () => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  return (
    <div className="space-y-4">
      <div className="sg-card p-4 space-y-3">
        <div className="flex items-center justify-between">
          <h3 className="text-sm font-bold text-ink-primary">FOFA 凭证</h3>
          <span className="text-xs text-ink-muted">
            {fofaCreds.configured
              ? fofaCreds.reachable
                ? "已配置且可用"
                : "已配置（未连通）"
              : "未配置"}
          </span>
        </div>
        <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
          <input
            className="sg-input text-xs"
            placeholder="FOFA Email"
            value={fofaCreds.email}
            onChange={(e) =>
              onChangeFofa({ ...fofaCreds, email: e.target.value })
            }
          />
          <input
            type="password"
            className="sg-input text-xs"
            placeholder="FOFA Key（留空保留）"
            value={fofaCreds.key}
            onChange={(e) => onChangeFofa({ ...fofaCreds, key: e.target.value })}
          />
          <button
            type="button"
            onClick={async () => {
              try {
                await api.post("/sync/fofa/creds", {
                  email: fofaCreds.email,
                  key: fofaCreds.key,
                });
                onChangeFofa((prev) => ({ ...prev, key: "" }));
                notify("success", "FOFA 凭证已保存");
                onReload();
              } catch (err) {
                notify(
                  "error",
                  err instanceof Error ? err.message : "保存 FOFA 凭证失败"
                );
              }
            }}
            className="sg-btn-primary text-xs"
          >
            保存 FOFA 凭证
          </button>
        </div>
      </div>

      <div className="sg-card p-4 space-y-3">
        <div className="flex items-center justify-between">
          <h3 className="text-sm font-bold text-ink-primary">Shodan 凭证</h3>
          <span className="text-xs text-ink-muted">
            {shodanCreds.configured
              ? `已配置 (${shodanCreds.api_key_hint})`
              : "未配置"}
          </span>
        </div>
        <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
          <input
            className="sg-input text-xs"
            placeholder="API Base URL"
            value={shodanCreds.base_url}
            onChange={(e) =>
              onChangeShodan({ ...shodanCreds, base_url: e.target.value })
            }
          />
          <input
            type="password"
            className="sg-input text-xs"
            placeholder="Shodan API Key"
            value={shodanCreds.api_key}
            onChange={(e) =>
              onChangeShodan({ ...shodanCreds, api_key: e.target.value })
            }
          />
          <button
            type="button"
            onClick={async () => {
              try {
                await api.post("/sync/shodan/creds", {
                  base_url: shodanCreds.base_url,
                  api_key: shodanCreds.api_key,
                });
                onChangeShodan((prev) => ({ ...prev, api_key: "" }));
                notify("success", "Shodan 凭证已保存");
                onReload();
              } catch (err) {
                notify(
                  "error",
                  err instanceof Error ? err.message : "保存 Shodan 凭证失败"
                );
              }
            }}
            className="sg-btn-primary text-xs"
          >
            保存 Shodan 凭证
          </button>
        </div>
      </div>

      <div className="sg-card p-4 space-y-3">
        <div className="flex items-center justify-between">
          <h3 className="text-sm font-bold text-ink-primary">
            ScopeSentry 资产同步凭证
          </h3>
          <span className="text-xs text-ink-muted">
            {ssCreds.configured ? `已配置 (${ssCreds.api_key_hint})` : "未配置"}
          </span>
        </div>
        <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
          <input
            className="sg-input text-xs"
            placeholder="https://scopesentry.example.com"
            value={ssCreds.base_url}
            onChange={(e) =>
              onChangeSs({ ...ssCreds, base_url: e.target.value })
            }
          />
          <input
            type="password"
            className="sg-input text-xs"
            placeholder="ScopeSentry API Key"
            value={ssCreds.api_key}
            onChange={(e) => onChangeSs({ ...ssCreds, api_key: e.target.value })}
          />
          <button
            type="button"
            onClick={async () => {
              try {
                await api.post("/sync/scopesentry/creds", {
                  base_url: ssCreds.base_url,
                  api_key: ssCreds.api_key,
                });
                onChangeSs((prev) => ({ ...prev, api_key: "" }));
                notify("success", "ScopeSentry 凭证已保存");
                onReload();
              } catch (err) {
                notify(
                  "error",
                  err instanceof Error
                    ? err.message
                    : "保存 ScopeSentry 凭证失败"
                );
              }
            }}
            className="sg-btn-primary text-xs"
          >
            保存 ScopeSentry
          </button>
        </div>
      </div>
    </div>
  );
}
