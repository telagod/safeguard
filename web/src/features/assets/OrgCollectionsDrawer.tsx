import { useState } from "react";
import { Building2, FolderKanban, Trash2 } from "lucide-react";
import { Drawer } from "../../components/Modal";
import { ConfirmDialog } from "../../components/ui/ConfirmDialog";
import { api } from "../../lib/api";
import { AssetCollection, AssetCompany } from "./assetsTypes";

export function OrgCollectionsDrawer({
  open,
  onClose,
  companies,
  collections,
  onRefreshMeta,
  onRefreshAssets,
  notify,
}: {
  open: boolean;
  onClose: () => void;
  companies: AssetCompany[];
  collections: AssetCollection[];
  onRefreshMeta: () => void;
  onRefreshAssets: () => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const [newCompanyName, setNewCompanyName] = useState("");
  const [scopeCompanyId, setScopeCompanyId] = useState("");
  const [scopeKind, setScopeKind] = useState("domain");
  const [scopeVal, setScopeVal] = useState("");
  const [confirmDeleteCol, setConfirmDeleteCol] =
    useState<AssetCollection | null>(null);

  return (
    <>
      <Drawer
        open={open}
        onClose={onClose}
        title="企业归属与资产合集"
        subtitle="配置企业范围自动归属规则与管理合集"
      >
        <div className="space-y-6 text-xs">
          <div className="space-y-2">
            <h4 className="font-semibold flex items-center gap-1.5 text-ink-primary">
              <Building2 className="w-4 h-4 text-ink-secondary" />
              <span>企业列表 ({companies.length})</span>
            </h4>
            <div className="flex gap-2">
              <input
                className="sg-input text-xs flex-1"
                placeholder="新增企业名称"
                value={newCompanyName}
                onChange={(e) => setNewCompanyName(e.target.value)}
              />
              <button
                type="button"
                onClick={async () => {
                  if (!newCompanyName.trim()) return;
                  try {
                    await api.post("/companies", {
                      name: newCompanyName.trim(),
                    });
                    setNewCompanyName("");
                    notify("success", "已添加企业");
                    onRefreshMeta();
                  } catch (err) {
                    notify(
                      "error",
                      err instanceof Error ? err.message : "添加企业失败"
                    );
                  }
                }}
                className="sg-btn-primary text-xs"
              >
                添加
              </button>
            </div>
            <div className="flex flex-wrap gap-1.5 pt-1">
              {companies.map((c) => (
                <span
                  key={c.id}
                  className="px-2.5 py-1 rounded-lg bg-subtle border border-hairline text-ink-primary"
                >
                  #{c.id} {c.name}
                </span>
              ))}
            </div>
          </div>

          {companies.length > 0 && (
            <div className="space-y-2 pt-3 border-t border-hairline">
              <div className="font-semibold text-ink-primary">
                添加企业归属范围
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
                <select
                  className="sg-input text-xs"
                  value={scopeCompanyId}
                  onChange={(e) => setScopeCompanyId(e.target.value)}
                >
                  <option value="">选择企业</option>
                  {companies.map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.name}
                    </option>
                  ))}
                </select>
                <select
                  className="sg-input text-xs"
                  value={scopeKind}
                  onChange={(e) => setScopeKind(e.target.value)}
                >
                  <option value="domain">域名</option>
                  <option value="cidr">CIDR</option>
                  <option value="ip">IP</option>
                  <option value="icp">ICP 备案</option>
                  <option value="keyword">关键词</option>
                </select>
                <input
                  className="sg-input text-xs"
                  placeholder="规则值"
                  value={scopeVal}
                  onChange={(e) => setScopeVal(e.target.value)}
                />
              </div>
              <button
                type="button"
                onClick={async () => {
                  if (!scopeCompanyId || !scopeVal.trim()) return;
                  try {
                    await api.post(`/companies/${scopeCompanyId}/scope`, {
                      kind: scopeKind,
                      value: scopeVal.trim(),
                    });
                    await api.post("/companies/reattribute", {});
                    setScopeVal("");
                    notify("success", "已添加范围并重算资产归属");
                    onRefreshAssets();
                  } catch (err) {
                    notify(
                      "error",
                      err instanceof Error ? err.message : "绑定范围失败"
                    );
                  }
                }}
                className="sg-btn-secondary text-xs"
              >
                绑定并重算归属
              </button>
            </div>
          )}

          <div className="space-y-2 pt-3 border-t border-hairline">
            <h4 className="font-semibold flex items-center gap-1.5 text-ink-primary">
              <FolderKanban className="w-4 h-4 text-ink-secondary" />
              <span>资产合集 ({collections.length})</span>
            </h4>
            <div className="space-y-1.5">
              {collections.map((c) => (
                <div
                  key={c.id}
                  className="flex items-center justify-between p-2.5 rounded-lg border border-hairline bg-elevated"
                >
                  <div>
                    <div className="font-medium text-ink-primary">{c.name}</div>
                    <div className="text-[11px] text-ink-muted">
                      来源 {c.source} · {c.asset_count} 项资产
                    </div>
                  </div>
                  <button
                    type="button"
                    onClick={() => setConfirmDeleteCol(c)}
                    className="sg-btn-danger text-xs py-1 px-2"
                  >
                    <Trash2 className="w-3 h-3" />
                  </button>
                </div>
              ))}
            </div>
          </div>
        </div>
      </Drawer>

      <ConfirmDialog
        open={!!confirmDeleteCol}
        title="确认删除资产合集"
        description={
          confirmDeleteCol
            ? `确认删除资产合集「${confirmDeleteCol.name}」？合集内的资产本身不会被删除。`
            : ""
        }
        confirmLabel="确认删除"
        onConfirm={async () => {
          if (!confirmDeleteCol) return;
          const target = confirmDeleteCol;
          setConfirmDeleteCol(null);
          try {
            await api.del(`/collections/${target.id}`);
            notify("success", `已删除合集「${target.name}」`);
            onRefreshMeta();
          } catch (err) {
            notify(
              "error",
              err instanceof Error ? err.message : "删除合集失败"
            );
          }
        }}
        onCancel={() => setConfirmDeleteCol(null)}
      />
    </>
  );
}
