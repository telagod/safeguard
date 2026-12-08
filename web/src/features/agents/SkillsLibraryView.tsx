import { FormEvent } from "react";
import { AlertTriangle, Trash2 } from "lucide-react";
import { Modal } from "../../components/Modal";
import { CapabilitiesCatalog, MissingSkillRow } from "../../types";

export interface EditingSkillState {
  name: string;
  content: string;
  isNew: boolean;
}

export function SkillsLibraryView({
  catalog,
  missingSkills,
  editingSkill,
  onOpenSkillEditor,
  onSetEditingSkill,
  onSaveSkill,
  onDeleteSkill,
}: {
  catalog: CapabilitiesCatalog | null;
  missingSkills: MissingSkillRow[];
  editingSkill: EditingSkillState | null;
  onOpenSkillEditor: (name: string) => void;
  onSetEditingSkill: (next: EditingSkillState | null) => void;
  onSaveSkill: (e: FormEvent) => void;
  onDeleteSkill: (name: string) => void;
}) {
  return (
    <div className="space-y-4">
      {missingSkills.length > 0 && (
        <div className="sg-card p-4 border-amber-300 dark:border-amber-500/40 bg-amber-50/50 dark:bg-amber-500/5">
          <div className="flex items-center gap-2 text-xs font-semibold text-amber-700 dark:text-amber-300 mb-2">
            <AlertTriangle className="w-4 h-4" />
            <span>检测到 Agent 尝试读取但缺失的 Skill（点击一键创建）</span>
          </div>
          <div className="flex flex-wrap gap-2">
            {missingSkills.map((ms) => (
              <button
                key={ms.name}
                type="button"
                onClick={() =>
                  onSetEditingSkill({
                    name: ms.name,
                    content: `---\nname: ${ms.name}\ndescription: 针对 ${ms.name} 的标准操作指南\n---\n\n# ${ms.name}\n\n1. 优先复用脚本库。\n`,
                    isNew: true,
                  })
                }
                className="text-xs px-2.5 py-1 rounded-lg border border-amber-400/50 bg-elevated text-ink-primary hover:border-edge-strong transition-colors"
              >
                + {ms.name} (命中 {ms.hit_count} 次)
              </button>
            ))}
          </div>
        </div>
      )}

      <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
        {(catalog?.skills ?? []).map((sk) => (
          <div
            key={sk.name}
            className="sg-card p-4 flex flex-col justify-between gap-3"
          >
            <div>
              <div className="text-sm font-semibold font-mono text-ink-primary">
                {sk.name}
              </div>
              <p className="text-xs text-ink-secondary mt-1 line-clamp-3">
                {sk.description || "暂无描述"}
              </p>
            </div>
            <div className="flex items-center justify-end gap-2 pt-2 border-t border-hairline">
              <button
                type="button"
                onClick={() => onOpenSkillEditor(sk.name)}
                className="sg-btn-secondary text-xs py-1 px-2.5"
              >
                编辑 SKILL.md
              </button>
              <button
                type="button"
                onClick={() => onDeleteSkill(sk.name)}
                className="sg-btn-danger text-xs py-1 px-2"
                title="删除 Skill"
              >
                <Trash2 className="w-3 h-3" />
              </button>
            </div>
          </div>
        ))}
      </div>

      {/* Skill Editor Modal */}
      <Modal
        open={!!editingSkill}
        onClose={() => onSetEditingSkill(null)}
        title={
          editingSkill?.isNew ? "新建 Skill" : `编辑 Skill · ${editingSkill?.name}`
        }
      >
        {editingSkill && (
          <form onSubmit={onSaveSkill} className="space-y-3">
            <div>
              <label className="block text-xs text-ink-muted mb-1">
                Skill 名称
              </label>
              <input
                className="sg-input font-mono text-xs"
                disabled={!editingSkill.isNew}
                value={editingSkill.name}
                onChange={(e) =>
                  onSetEditingSkill({ ...editingSkill, name: e.target.value })
                }
                required
              />
            </div>
            <div>
              <label className="block text-xs text-ink-muted mb-1">
                SKILL.md 内容
              </label>
              <textarea
                rows={12}
                className="sg-input font-mono text-xs"
                value={editingSkill.content}
                onChange={(e) =>
                  onSetEditingSkill({ ...editingSkill, content: e.target.value })
                }
                required
              />
            </div>
            <div className="flex justify-end gap-2">
              <button
                type="button"
                onClick={() => onSetEditingSkill(null)}
                className="sg-btn-secondary"
              >
                取消
              </button>
              <button type="submit" className="sg-btn-primary">
                保存 Skill
              </button>
            </div>
          </form>
        )}
      </Modal>
    </div>
  );
}
