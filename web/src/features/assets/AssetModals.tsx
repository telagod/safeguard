import { FormEvent, useState } from "react";
import { Play, Sparkles } from "lucide-react";
import { Drawer, Modal } from "../../components/Modal";
import { CATEGORY_LABELS } from "../../lib/format";
import { AgentRecord, Asset } from "../../types";

export function AssetDetailDrawer({
  asset,
  onClose,
  onUpdateAsset,
  onDispatchSingle,
}: {
  asset: Asset | null;
  onClose: () => void;
  onUpdateAsset: (
    id: number,
    opts: { category?: string; triage_status?: string }
  ) => Promise<boolean>;
  onDispatchSingle: (id: number) => void;
}) {
  return (
    <Drawer
      open={!!asset}
      onClose={onClose}
      title={asset ? asset.host || asset.ip || `#${asset.id}` : ""}
      subtitle={
        asset
          ? `${CATEGORY_LABELS[asset.category] || asset.category} · ${asset.kind}`
          : ""
      }
    >
      {asset && (
        <div className="space-y-4 text-xs">
          <div className="grid grid-cols-2 gap-3 sg-card-elevated p-3.5">
            <div>
              <div className="text-ink-muted">IP 地址</div>
              <div className="font-mono mt-0.5 text-ink-primary">
                {asset.ip || "—"}
              </div>
            </div>
            <div>
              <div className="text-ink-muted">端口 / 协议</div>
              <div className="font-mono mt-0.5 text-ink-primary">
                {asset.port || "—"} / {asset.proto_or_method || "—"}
              </div>
            </div>
            <div>
              <div className="text-ink-muted">路径</div>
              <div className="font-mono mt-0.5 break-all text-ink-primary">
                {asset.path || "/"}
              </div>
            </div>
            <div>
              <div className="text-ink-muted">HTTP 状态码</div>
              <div className="font-mono mt-0.5 text-ink-primary">
                {asset.status_code || "—"}
              </div>
            </div>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <div>
              <label className="block text-ink-secondary mb-1">
                修改专业分类（自动锁定）
              </label>
              <select
                className="sg-input text-xs"
                value={asset.category}
                onChange={async (e) => {
                  await onUpdateAsset(asset.id, { category: e.target.value });
                }}
              >
                {Object.entries(CATEGORY_LABELS).map(([k, lbl]) => (
                  <option key={k} value={k}>
                    {lbl}
                  </option>
                ))}
              </select>
            </div>
            <div>
              <label className="block text-ink-secondary mb-1">处置状态</label>
              <select
                className="sg-input text-xs"
                value={asset.triage_status}
                onChange={async (e) => {
                  await onUpdateAsset(asset.id, {
                    triage_status: e.target.value,
                  });
                }}
              >
                <option value="unprocessed">待处理</option>
                <option value="processing">处理中</option>
                <option value="done">已处理</option>
                <option value="ignored">已忽略</option>
              </select>
            </div>
          </div>

          <div>
            <div className="text-ink-secondary mb-1">完整属性 JSON</div>
            <pre className="p-3 rounded-xl bg-code text-[#F2EFE9] border border-white/10 font-mono text-[11px] overflow-x-auto">
              {JSON.stringify(asset.props, null, 2)}
            </pre>
          </div>

          <div className="flex gap-2">
            <button
              type="button"
              onClick={() => onDispatchSingle(asset.id)}
              className="sg-btn-primary text-xs"
            >
              <Play className="w-3.5 h-3.5" />
              <span>派发 Agent 处理此资产</span>
            </button>
          </div>
        </div>
      )}
    </Drawer>
  );
}

export function AssetDispatchModal({
  open,
  onClose,
  selectedCount,
  agents,
  onSubmit,
}: {
  open: boolean;
  onClose: () => void;
  selectedCount: number;
  agents: AgentRecord[];
  onSubmit: (agentKey: string, goal: string) => Promise<void>;
}) {
  const [dispatchAgent, setDispatchAgent] = useState("worker");
  const [dispatchGoal, setDispatchGoal] = useState(
    "对选定资产进行深度安全排查与漏洞验证"
  );
  const [busy, setBusy] = useState(false);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    try {
      await onSubmit(dispatchAgent, dispatchGoal);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={`派发 ${selectedCount} 项资产给 Agent`}
    >
      <form onSubmit={(e) => void handleSubmit(e)} className="space-y-3">
        <div>
          <label className="block text-xs text-ink-secondary mb-1">
            选择执行 Agent
          </label>
          <select
            className="sg-input text-xs"
            value={dispatchAgent}
            onChange={(e) => setDispatchAgent(e.target.value)}
          >
            {agents.map((a) => (
              <option key={a.key} value={a.key}>
                {a.name} ({a.role})
              </option>
            ))}
          </select>
        </div>
        <div>
          <label className="block text-xs text-ink-secondary mb-1">
            任务指令
          </label>
          <textarea
            rows={3}
            className="sg-input text-xs"
            value={dispatchGoal}
            onChange={(e) => setDispatchGoal(e.target.value)}
            required
          />
        </div>
        <div className="flex justify-end gap-2">
          <button
            type="button"
            onClick={onClose}
            className="sg-btn-secondary"
          >
            取消
          </button>
          <button type="submit" disabled={busy} className="sg-btn-primary">
            <Sparkles className="w-3.5 h-3.5" />
            <span>{busy ? "派发中..." : "立即派发"}</span>
          </button>
        </div>
      </form>
    </Modal>
  );
}
