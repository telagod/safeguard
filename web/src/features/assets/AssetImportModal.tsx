import { FormEvent, useState } from "react";
import { CloudDownload } from "lucide-react";
import { Modal } from "../../components/Modal";
import { SegmentedControl } from "../../components/ui/SegmentedControl";
import { api } from "../../lib/api";
import { ImportTab } from "./assetsTypes";

export function AssetImportModal({
  open,
  onClose,
  onImported,
  notify,
}: {
  open: boolean;
  onClose: () => void;
  onImported: () => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const [importTab, setImportTab] = useState<ImportTab>("manual");
  const [manualKind, setManualKind] = useState("service");
  const [manualText, setManualText] = useState("");
  const [syncQuery, setSyncQuery] = useState("");
  const [syncColName, setSyncColName] = useState("");
  const [syncBusy, setSyncBusy] = useState(false);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setSyncBusy(true);
    try {
      if (importTab === "manual") {
        const lines = manualText
          .split(/\r?\n/)
          .map((s) => s.trim())
          .filter(Boolean);
        if (lines.length === 0) {
          notify("error", "请输入至少一行目标");
          setSyncBusy(false);
          return;
        }
        const inputs = lines.map((line) => {
          let host = line;
          let port = 0;
          let proto = "";
          let path = "/";
          if (line.startsWith("http://") || line.startsWith("https://")) {
            try {
              const u = new URL(line);
              host = u.hostname;
              proto = u.protocol.replace(":", "");
              port = u.port ? Number(u.port) : proto === "https" ? 443 : 80;
              path = `${u.pathname || "/"}${u.search || ""}`;
            } catch {
              // ignore
            }
          }
          return {
            kind: manualKind,
            host,
            ip: manualKind === "ip" ? host : "",
            port,
            proto_or_method: proto,
            path,
          };
        });
        const res = await api.post<{ inserted: number; updated: number }>(
          "/assets/batch",
          { assets: inputs, link_parents: true }
        );
        notify("success", `导入完成：新增 ${res.inserted}，更新 ${res.updated}`);
      } else if (importTab === "fofa") {
        await api.post("/sync/fofa/sync", {
          query: syncQuery,
          collection_name: syncColName || `fofa-${Date.now()}`,
          max_results: 200,
        });
        notify("success", "FOFA 资产同步完成");
      } else if (importTab === "shodan") {
        await api.post("/sync/shodan/sync", {
          query: syncQuery,
          collection_name: syncColName || `shodan-${Date.now()}`,
          max_results: 100,
        });
        notify("success", "Shodan 资产同步完成");
      } else {
        await api.post("/sync/scopesentry/sync", {
          project_id: syncQuery,
          collection_name: syncColName || `ss-${Date.now()}`,
        });
        notify("success", "ScopeSentry 资产同步完成");
      }
      onClose();
      setManualText("");
      onImported();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "导入/同步失败");
    } finally {
      setSyncBusy(false);
    }
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      title="录入或从外部平台同步资产"
      subtitle="入库后系统将自动按 8 大专业分类完成归类"
    >
      <div className="space-y-4">
        <SegmentedControl
          size="sm"
          tone="inverse"
          value={importTab}
          onChange={setImportTab}
          ariaLabel="资产录入来源"
          options={[
            { value: "manual", label: "批量粘贴目标" },
            { value: "fofa", label: "FOFA 同步" },
            { value: "shodan", label: "Shodan 同步" },
            { value: "scopesentry", label: "ScopeSentry 同步" },
          ]}
        />

        <form onSubmit={(e) => void handleSubmit(e)} className="space-y-3">
          {importTab === "manual" ? (
            <>
              <div>
                <label className="block text-xs text-ink-secondary mb-1">
                  默认底层类型
                </label>
                <select
                  className="sg-input text-xs"
                  value={manualKind}
                  onChange={(e) => setManualKind(e.target.value)}
                >
                  <option value="service">服务 / Web 站点 (URL/Host)</option>
                  <option value="root_domain">主域名</option>
                  <option value="subdomain">子域名</option>
                  <option value="ip">IP 地址</option>
                  <option value="endpoint">API 端点</option>
                </select>
              </div>
              <div>
                <label className="block text-xs text-ink-secondary mb-1">
                  每行一条目标（支持 URL / 域名 / IP）
                </label>
                <textarea
                  rows={6}
                  className="sg-input font-mono text-xs"
                  placeholder={
                    "https://api.example.com\n10.0.0.15\nportal.example.com"
                  }
                  value={manualText}
                  onChange={(e) => setManualText(e.target.value)}
                />
              </div>
            </>
          ) : (
            <>
              <div>
                <label className="block text-xs text-ink-secondary mb-1">
                  {importTab === "scopesentry"
                    ? "ScopeSentry 项目 ID"
                    : "搜索语法 Query"}
                </label>
                <input
                  className="sg-input font-mono text-xs"
                  placeholder={
                    importTab === "fofa"
                      ? 'domain="example.com"'
                      : importTab === "shodan"
                      ? "hostname:example.com"
                      : "project_id"
                  }
                  value={syncQuery}
                  onChange={(e) => setSyncQuery(e.target.value)}
                  required
                />
              </div>
              <div>
                <label className="block text-xs text-ink-secondary mb-1">
                  目标合集名称
                </label>
                <input
                  className="sg-input text-xs"
                  placeholder="如：example-prod-2026"
                  value={syncColName}
                  onChange={(e) => setSyncColName(e.target.value)}
                />
              </div>
            </>
          )}

          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={onClose}
              className="sg-btn-secondary"
            >
              取消
            </button>
            <button
              type="submit"
              disabled={syncBusy}
              className="sg-btn-primary"
            >
              <CloudDownload className="w-3.5 h-3.5" />
              <span>{syncBusy ? "执行中..." : "立即导入"}</span>
            </button>
          </div>
        </form>
      </div>
    </Modal>
  );
}
