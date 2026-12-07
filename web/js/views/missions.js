const MissionsView = (() => {
  let state = {
    tasks: [],
    selectedId: null,
    subtab: "graph",
    statusFilter: "all",
    categoryFilter: "all",
    q: "",
    overview: null,
    selectedNode: null,
    lastDagSig: "",
    activity: [],
    chatMode: "ask",
    chatHistory: new Map(),
    wsPath: "",
    wsData: null,
    taskRules: [],
    taskScopes: [],
    taskScopeTotal: 0,
    scopeQ: "",
    scopeLimit: 80,
    taskAssets: [],
    checkedTaskIds: new Set(),
    categories: [],
    templates: [],
    llmProfiles: [],
  };

  let currentRoot = null;
  let unsubSse = null;
  let sseTimer = null;

  function shouldSendChatKey(ev) {
    if (ev.key !== "Enter") return false;
    let mode = "enter";
    try {
      mode = localStorage.getItem("sg_chat_send_mode") || "enter";
    } catch {
      // ignore storage errors
    }
    return mode === "ctrl_enter" ? ev.ctrlKey || ev.metaKey : !ev.shiftKey;
  }

  function openNewTaskModal(onCreated, prefill = null) {
    const p = prefill || {};
    UI.openModal({
      title: p.name ? `从模板创建任务 (${p.name})` : "新建自主安全探索任务",
      bodyHtml: `
        <div class="form-grid">
          <label class="field">任务标题<input id="nt-title" placeholder="如：生产 API 越权深度审计" value="${UI.esc(p.title || "")}"></label>
          <label class="field">并发 Worker 数<input id="nt-workers" type="number" min="1" max="16" value="${Number(p.max_workers || 3)}"></label>
          <label class="field">预算超时 (秒，0=不限)<input id="nt-timeout" type="number" min="0" value="${Number(p.timeout_seconds || 0)}"></label>
          <label class="field">关联资产集合 ID (逗号分隔)<input id="nt-cols" placeholder="可选，如 1,2"></label>
        </div>
        <label class="field" style="margin-top:10px">测试目标 (Round-0 自动最小范围拆解)<textarea id="nt-goal" placeholder="如：验证 https://api.example.com 的认证绕过与 IDOR 风险">${UI.esc(p.goal || "")}</textarea></label>
        <label class="field" style="margin-top:10px">补充约束 / 说明<textarea id="nt-desc" style="min-height:56px" placeholder="可选：仅限只读验证，禁止修改数据">${UI.esc(p.description || "")}</textarea></label>
        <label class="check-row" style="margin-top:10px"><input type="checkbox" id="nt-auto" checked> 创建后立即启动执行引擎</label>
      `,
      actionsHtml: `
        <button class="btn" id="nt-cancel">取消</button>
        <button class="btn primary" id="nt-submit">创建任务</button>
      `,
      onMount: (root) => {
        root.querySelector("#nt-cancel")?.addEventListener("click", UI.closeOverlay);
        root.querySelector("#nt-submit")?.addEventListener("click", async () => {
          const title = root.querySelector("#nt-title").value.trim();
          const goal = root.querySelector("#nt-goal").value.trim();
          const description = root.querySelector("#nt-desc").value.trim();
          const max_workers = Number(root.querySelector("#nt-workers").value || 3);
          const timeout_seconds = Number(root.querySelector("#nt-timeout").value || 0);
          const auto_start = root.querySelector("#nt-auto").checked;
          const collection_ids = root
            .querySelector("#nt-cols")
            .value.split(",")
            .map((s) => Number(s.trim()))
            .filter((n) => Number.isFinite(n) && n > 0);
          if (!title || !goal) {
            UI.toast("请填写任务标题和测试目标", "err");
            return;
          }
          try {
            const task = await Api.post("/tasks", {
              title,
              goal,
              description,
              max_workers,
              timeout_seconds,
              collection_ids,
              auto_start,
            });
            UI.closeOverlay();
            UI.toast(`任务 #${task.id} 已创建`, "ok");
            if (onCreated) onCreated(task.id);
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
      },
    });
  }

  function openEditTaskModal(curTask) {
    UI.openModal({
      title: `编辑任务 #${curTask.id}`,
      bodyHtml: `
        <div class="form-grid">
          <label class="field">标题<input id="et-title" value="${UI.esc(curTask.title)}"></label>
          <label class="field">并发 Worker<input id="et-workers" type="number" min="1" max="32" value="${curTask.max_workers}"></label>
          <label class="field">超时 (秒)<input id="et-timeout" type="number" min="0" value="${curTask.timeout_seconds || 0}"></label>
          <label class="field">单任务 Token 上限 (0=不限)<input id="et-budget" type="number" min="0" value="${curTask.token_budget || 0}"></label>
          <label class="field">任务分类<select id="et-cat">
            <option value="">未分类</option>
            ${state.categories.map((c) => `<option value="${c.id}" ${curTask.category_id === c.id ? "selected" : ""}>${UI.esc(UI.clip(c.name, 26))}</option>`).join("")}
          </select></label>
          <label class="field">专属 LLM 配置<select id="et-llm">
            <option value="">跟随全局容灾池</option>
            ${state.llmProfiles.map((p) => `<option value="${p.id}" ${curTask.llm_profile_id === p.id ? "selected" : ""}>${UI.esc(UI.clip(`${p.name} (${p.model})`, 28))}</option>`).join("")}
          </select></label>
        </div>
        <label class="field" style="margin-top:10px">目标<textarea id="et-goal">${UI.esc(curTask.goal)}</textarea></label>
        <label class="field" style="margin-top:10px">说明<textarea id="et-desc" style="min-height:56px">${UI.esc(curTask.description || "")}</textarea></label>
      `,
      actionsHtml: `<button class="btn" id="et-cancel">取消</button><button class="btn primary" id="et-save">保存修改</button>`,
      onMount: (root) => {
        root.querySelector("#et-cancel")?.addEventListener("click", UI.closeOverlay);
        root.querySelector("#et-save")?.addEventListener("click", async () => {
          const catRaw = root.querySelector("#et-cat").value;
          const llmRaw = root.querySelector("#et-llm").value;
          try {
            await Api.patch(`/tasks/${curTask.id}`, {
              title: root.querySelector("#et-title").value.trim(),
              goal: root.querySelector("#et-goal").value.trim(),
              description: root.querySelector("#et-desc").value.trim(),
              max_workers: Number(root.querySelector("#et-workers").value || 3),
              timeout_seconds: Number(root.querySelector("#et-timeout").value || 0),
              token_budget: Number(root.querySelector("#et-budget").value || 0),
              category_id: catRaw ? Number(catRaw) : null,
            });
            await Api.put(`/tasks/${curTask.id}/llm`, {
              profile_id: llmRaw ? Number(llmRaw) : null,
            });
            UI.closeOverlay();
            UI.toast("任务元数据与模型绑定已更新", "ok");
            await loadTasks(curTask.id);
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
      },
    });
  }

  async function openCategoriesTemplatesDrawer() {
    UI.openDrawer({
      title: "任务分类与模板库",
      subtitle: "按业务域归类任务 · 一键保存/复用高频探索模板",
      bodyHtml: UI.skeleton(5),
      onMount: async (root) => {
        const draw = async () => {
          const [catRes, tplRes] = await Promise.all([
            Api.get("/task-categories"),
            Api.get("/task-templates"),
          ]);
          state.categories = (catRes && catRes.items) || [];
          state.templates = (tplRes && tplRes.items) || [];
          const bd = root.querySelector("#sg-overlay-body");
          if (!bd) return;
          bd.innerHTML = `
            <div class="card" style="margin-bottom:12px">
              <div class="card-hd"><div class="card-title">任务分类 (${state.categories.length})</div></div>
              <div class="toolbar">
                <input id="ct-new-name" class="field-grow" placeholder="新分类名称（如：互联网资产巡检）">
                <button class="btn sm primary" id="ct-add-btn">新建分类</button>
              </div>
              <div class="feed-list">
                ${
                  state.categories.length
                    ? state.categories.map((c) => `
                      <div class="feed-item">
                        <div class="feed-item-hd" style="margin:0">
                          <strong class="truncate">${UI.esc(c.name)}</strong>
                          <div class="row-actions">
                            <button class="btn xs" data-ren-cat="${c.id}" data-cur="${UI.esc(c.name)}">重命名</button>
                            <button class="btn xs danger" data-del-cat="${c.id}">删除</button>
                          </div>
                        </div>
                      </div>`).join("")
                    : `<div class="empty">暂无分类</div>`
                }
              </div>
            </div>

            <div class="card">
              <div class="card-hd"><div class="card-title">任务模板 (${state.templates.length})</div></div>
              <div class="form-grid" style="margin-bottom:8px">
                <input id="tp-name" placeholder="模板名称">
                <input id="tp-title" placeholder="默认任务标题">
                <input id="tp-workers" type="number" value="3" min="1" max="16">
                <input id="tp-timeout" type="number" value="600" min="0" placeholder="超时(s)">
              </div>
              <textarea id="tp-goal" placeholder="默认探索目标..." style="min-height:60px;margin-bottom:8px"></textarea>
              <div class="toolbar">
                <input id="tp-budget" class="field-sm" type="number" value="0" min="0" placeholder="Token上限">
                <button class="btn sm primary" id="tp-save-btn">保存模板</button>
              </div>
              <div class="feed-list">
                ${
                  state.templates.length
                    ? state.templates.map((t) => `
                      <div class="feed-item">
                        <div class="feed-item-hd">
                          <div class="feed-item-meta">
                            <strong class="truncate">${UI.esc(t.name)}</strong>
                            ${UI.badge(`W=${t.max_workers}`, "st-muted tnum")}
                          </div>
                          <div class="row-actions">
                            <button class="btn xs ok" data-use-tpl="${t.id}">从此新建</button>
                            <button class="btn xs danger" data-del-tpl="${t.id}">删除</button>
                          </div>
                        </div>
                        <div class="muted truncate">${UI.esc(t.goal || t.title)}</div>
                      </div>`).join("")
                    : `<div class="empty">暂无任务模板</div>`
                }
              </div>
            </div>`;

          bd.querySelector("#ct-add-btn")?.addEventListener("click", async () => {
            const name = bd.querySelector("#ct-new-name").value.trim();
            if (!name) return;
            try {
              await Api.post("/task-categories", { name });
              UI.toast("分类已创建", "ok");
              await draw();
              render();
            } catch (e) {
              UI.toast(e.message, "err");
            }
          });
          bd.querySelectorAll("[data-ren-cat]").forEach((b) => {
            b.addEventListener("click", async () => {
              const name = window.prompt("新分类名称", b.dataset.cur || "");
              if (!name || !name.trim()) return;
              try {
                await Api.patch(`/task-categories/${b.dataset.renCat}`, { name: name.trim() });
                await draw();
                render();
              } catch (e) {
                UI.toast(e.message, "err");
              }
            });
          });
          bd.querySelectorAll("[data-del-cat]").forEach((b) => {
            b.addEventListener("click", async () => {
              try {
                await Api.del(`/task-categories/${b.dataset.delCat}`);
                await draw();
                render();
              } catch (e) {
                UI.toast(e.message, "err");
              }
            });
          });
          bd.querySelector("#tp-save-btn")?.addEventListener("click", async () => {
            const name = bd.querySelector("#tp-name").value.trim();
            if (!name) return UI.toast("请填写模板名称", "err");
            try {
              await Api.post("/task-templates", {
                name,
                title: bd.querySelector("#tp-title").value.trim() || name,
                goal: bd.querySelector("#tp-goal").value.trim(),
                max_workers: Number(bd.querySelector("#tp-workers").value || 3),
                timeout_seconds: Number(bd.querySelector("#tp-timeout").value || 0),
                token_budget: Number(bd.querySelector("#tp-budget").value || 0),
              });
              UI.toast("模板已保存", "ok");
              await draw();
            } catch (e) {
              UI.toast(e.message, "err");
            }
          });
          bd.querySelectorAll("[data-use-tpl]").forEach((b) => {
            b.addEventListener("click", () => {
              const tpl = state.templates.find((x) => x.id === Number(b.dataset.useTpl));
              openNewTaskModal((id) => loadTasks(id), tpl);
            });
          });
          bd.querySelectorAll("[data-del-tpl]").forEach((b) => {
            b.addEventListener("click", async () => {
              try {
                await Api.del(`/task-templates/${b.dataset.delTpl}`);
                await draw();
              } catch (e) {
                UI.toast(e.message, "err");
              }
            });
          });
        };
        await draw();
      },
    });
  }

  async function openSchedulesDrawer() {
    UI.openDrawer({
      title: "定时持续巡检 & 新增漏洞 Diff 告警",
      subtitle: "后台自动调度执行 · 对比上次任务基线识别新增暴露漏洞",
      bodyHtml: UI.skeleton(5),
      onMount: async (root) => {
        const draw = async () => {
          const res = await Api.get("/schedules");
          const jobs = (res && res.items) || [];
          const bd = root.querySelector("#sg-overlay-body");
          if (!bd) return;
          bd.innerHTML = `
            <div class="card" style="margin-bottom:12px">
              <div class="card-title" style="margin-bottom:8px">创建定时巡检任务</div>
              <div class="form-grid" style="margin-bottom:8px">
                <input id="sj-name" placeholder="计划名称 (如 Nightly API)">
                <input id="sj-int" type="number" min="1" value="1440" placeholder="间隔分钟">
                <input id="sj-col" type="number" min="1" placeholder="关联集合 ID (可选)">
                <input id="sj-title" placeholder="派生任务标题">
              </div>
              <textarea id="sj-goal" placeholder="巡检目标描述..." style="min-height:60px;margin-bottom:8px"></textarea>
              <button class="btn primary sm" id="sj-add">创建定时巡检</button>
            </div>
            <div class="feed-list" style="max-height:460px">
              ${
                jobs.length
                  ? jobs.map((j) => `
                    <div class="feed-item">
                      <div class="feed-item-hd">
                        <div class="feed-item-meta">
                          <strong class="truncate">#${j.id} ${UI.esc(j.name)}</strong>
                          ${UI.statusBadge(j.enabled ? "active" : "paused")}
                          ${UI.badge(`每 ${j.interval_minutes}m`, "st-muted tnum")}
                        </div>
                        <div class="row-actions">
                          <button class="btn xs ok" data-run-sj="${j.id}">执行</button>
                          <button class="btn xs" data-tog-sj="${j.id}">${j.enabled ? "停用" : "启用"}</button>
                          <button class="btn xs danger" data-del-sj="${j.id}">删除</button>
                        </div>
                      </div>
                      <div class="muted truncate">${UI.esc(j.goal)}</div>
                      <div class="muted tnum" style="font-size:11px;margin-top:4px">
                        上次任务: ${j.last_task_id ? `#${j.last_task_id}` : "-"} · 上次运行: ${UI.fmtTime(j.last_run_at)} · 下次: ${UI.fmtTime(j.next_run_at)}
                      </div>
                    </div>`).join("")
                  : `<div class="empty">暂无定时巡检计划</div>`
              }
            </div>`;

          bd.querySelector("#sj-add")?.addEventListener("click", async () => {
            const name = bd.querySelector("#sj-name").value.trim();
            const title = bd.querySelector("#sj-title").value.trim() || name;
            const goal = bd.querySelector("#sj-goal").value.trim();
            const colRaw = bd.querySelector("#sj-col").value.trim();
            if (!name || !goal) return UI.toast("请填写名称和目标", "err");
            try {
              await Api.post("/schedules", {
                name,
                title,
                goal,
                interval_minutes: Number(bd.querySelector("#sj-int").value || 60),
                collection_id: colRaw ? Number(colRaw) : null,
                enabled: true,
              });
              UI.toast("定时巡检已创建", "ok");
              await draw();
            } catch (e) {
              UI.toast(e.message, "err");
            }
          });
          bd.querySelectorAll("[data-run-sj]").forEach((b) => {
            b.addEventListener("click", async () => {
              try {
                const res = await Api.post(`/schedules/${b.dataset.runSj}/run`, {});
                const diff = res.diff || {};
                UI.toast(`已执行 -> 任务 #${res.task.id}（新增漏洞 ${diff.new_findings_count || 0}）`, "ok");
                await draw();
                loadTasks(res.task.id);
              } catch (e) {
                UI.toast(e.message, "err");
              }
            });
          });
          bd.querySelectorAll("[data-tog-sj]").forEach((b) => {
            b.addEventListener("click", async () => {
              const job = jobs.find((x) => x.id === Number(b.dataset.togSj));
              if (!job) return;
              try {
                await Api.patch(`/schedules/${job.id}`, { ...job, enabled: !job.enabled });
                await draw();
              } catch (e) {
                UI.toast(e.message, "err");
              }
            });
          });
          bd.querySelectorAll("[data-del-sj]").forEach((b) => {
            b.addEventListener("click", async () => {
              try {
                await Api.del(`/schedules/${b.dataset.delSj}`);
                await draw();
              } catch (e) {
                UI.toast(e.message, "err");
              }
            });
          });
        };
        await draw();
      },
    });
  }

  async function openArchivesDrawer() {
    UI.openDrawer({
      title: "服务端托管归档库 (Zstd 快照)",
      subtitle: "内置 Zstd 压缩任务快照管理 · 一键克隆恢复为新任务",
      bodyHtml: UI.skeleton(4),
      onMount: async (root) => {
        const draw = async () => {
          const res = await Api.get("/task-archives");
          const list = (res && res.items) || [];
          const bd = root.querySelector("#sg-overlay-body");
          if (!bd) return;
          bd.innerHTML = list.length
            ? `<div class="feed-list" style="max-height:540px">${list
                .map(
                  (a) => `<div class="feed-item">
                    <div class="feed-item-hd">
                      <div class="feed-item-meta">
                        <strong class="truncate">#${a.id} ${UI.esc(a.title)}</strong>
                        ${UI.badge(UI.fmtBytes(a.size_bytes), "st-muted tnum")}
                      </div>
                      <div class="row-actions">
                        <button class="btn xs ok" data-rest-ar="${a.id}">恢复</button>
                        <button class="btn xs danger" data-del-ar="${a.id}">删除</button>
                      </div>
                    </div>
                    <div class="muted truncate">${UI.esc(a.goal)} · 来源任务 #${a.task_id || "-"} · ${UI.fmtTime(a.created_at)}</div>
                  </div>`
                )
                .join("")}</div>`
            : `<div class="empty">归档库为空（请在任务卡片点击「存归档库」）</div>`;

          bd.querySelectorAll("[data-rest-ar]").forEach((b) => {
            b.addEventListener("click", async () => {
              try {
                const t = await Api.post(`/task-archives/${b.dataset.restAr}/restore`, {});
                UI.closeOverlay();
                UI.toast(`已恢复归档 -> 任务 #${t.id}`, "ok");
                await loadTasks(t.id);
              } catch (e) {
                UI.toast(e.message, "err");
              }
            });
          });
          bd.querySelectorAll("[data-del-ar]").forEach((b) => {
            b.addEventListener("click", async () => {
              try {
                await Api.del(`/task-archives/${b.dataset.delAr}`);
                await draw();
              } catch (e) {
                UI.toast(e.message, "err");
              }
            });
          });
        };
        await draw();
      },
    });
  }

  async function openConversationsDrawer() {
    let activeId = null;
    UI.openDrawer({
      title: "持久化多会话 AI 指挥对话",
      subtitle: "支持上下文持久化 · @ 引用资产/任务/漏洞",
      bodyHtml: UI.skeleton(5),
      onMount: async (root) => {
        const draw = async () => {
          const cRes = await Api.get("/conversations");
          const convs = (cRes && cRes.items) || [];
          if (!activeId || !convs.some((c) => c.id === activeId)) {
            activeId = convs[0] ? convs[0].id : null;
          }
          let msgs = [];
          if (activeId) {
            const mRes = await Api.get(`/conversations/${activeId}/messages`);
            msgs = (mRes && mRes.items) || [];
          }
          const bd = root.querySelector("#sg-overlay-body");
          if (!bd) return;
          bd.innerHTML = `
            <div class="toolbar">
              <select id="cv-sel" class="field-grow">
                ${convs.length ? convs.map((c) => `<option value="${c.id}" ${c.id === activeId ? "selected" : ""}>#${c.id} ${UI.esc(UI.clip(c.title, 26))}${c.task_id ? ` (T#${c.task_id})` : ""}</option>`).join("") : `<option value="">暂无会话</option>`}
              </select>
              <button class="btn sm primary" id="cv-new">+ 新建会话</button>
              ${activeId ? `<button class="btn sm danger" id="cv-del">删会话</button>` : ""}
            </div>
            <div class="toolbar">
              <input id="cv-mention-q" class="field-grow" placeholder="@ 搜索资产 / 任务 / 漏洞插入上下文...">
              <button class="btn sm" id="cv-mention-btn">查找引用</button>
            </div>
            <div id="cv-mention-res" class="pills" style="margin-bottom:8px"></div>
            <div class="chat-box" id="cv-box" style="margin-bottom:10px">
              ${
                msgs.length
                  ? msgs
                      .map(
                        (m) => `<div class="chat-msg ${m.role === "user" ? "user" : "bot"}">${m.role === "user" ? UI.esc(m.content) : UI.renderMarkdownSafe(m.content)}</div>`
                      )
                      .join("")
                  : `<div class="empty">选择或新建会话开始持久对话</div>`
              }
            </div>
            ${
              activeId
                ? `<div class="toolbar" style="margin-bottom:0">
                    <input id="cv-msg-inp" class="field-grow" placeholder="输入消息...">
                    <button class="btn primary sm" id="cv-send">发送</button>
                  </div>`
                : ""
            }`;

          bd.querySelector("#cv-sel")?.addEventListener("change", (ev) => {
            activeId = Number(ev.target.value) || null;
            draw();
          });
          bd.querySelector("#cv-new")?.addEventListener("click", async () => {
            const title = window.prompt("会话标题", state.selectedId ? `任务 #${state.selectedId} 分析` : "安全分析会话");
            if (title === null) return;
            try {
              const c = await Api.post("/conversations", {
                title: title.trim() || "新对话",
                task_id: state.selectedId || null,
              });
              activeId = c.id;
              await draw();
            } catch (e) {
              UI.toast(e.message, "err");
            }
          });
          bd.querySelector("#cv-del")?.addEventListener("click", async () => {
            if (!activeId) return;
            try {
              await Api.del(`/conversations/${activeId}`);
              activeId = null;
              await draw();
            } catch (e) {
              UI.toast(e.message, "err");
            }
          });
          bd.querySelector("#cv-mention-btn")?.addEventListener("click", async () => {
            const q = bd.querySelector("#cv-mention-q").value.trim();
            try {
              const r = await Api.get(`/chat/mentions?q=${encodeURIComponent(q)}&limit=10`);
              const items = (r && r.items) || [];
              const box = bd.querySelector("#cv-mention-res");
              box.innerHTML = items.length
                ? items.map((m) => `<button class="pill" data-ins="${UI.esc(m.label)}">${UI.esc(UI.clip(m.label, 28))}</button>`).join("")
                : `<span class="muted">无匹配上下文对象</span>`;
              box.querySelectorAll("[data-ins]").forEach((btn) => {
                btn.addEventListener("click", () => {
                  const inp = bd.querySelector("#cv-msg-inp");
                  if (inp) {
                    inp.value = `${inp.value} ${btn.dataset.ins} `.trimStart();
                    inp.focus();
                  }
                });
              });
            } catch (e) {
              UI.toast(e.message, "err");
            }
          });
          const sendConv = async () => {
            const inp = bd.querySelector("#cv-msg-inp");
            const content = inp ? inp.value.trim() : "";
            if (!content || !activeId) return;
            try {
              await Api.post(`/conversations/${activeId}/messages`, { content });
              await draw();
            } catch (e) {
              UI.toast(e.message, "err");
            }
          };
          bd.querySelector("#cv-send")?.addEventListener("click", sendConv);
          bd.querySelector("#cv-msg-inp")?.addEventListener("keydown", (ev) => {
            if (shouldSendChatKey(ev)) {
              ev.preventDefault();
              sendConv();
            }
          });
        };
        await draw();
      },
    });
  }

  function filteredTasks() {
    const q = state.q.trim().toLowerCase();
    return state.tasks.filter((t) => {
      const isActive = ["running", "paused", "queued", "settling"].includes(t.status);
      if (state.statusFilter === "active" && !isActive) return false;
      if (state.statusFilter === "terminal" && isActive) return false;
      if (state.categoryFilter !== "all" && String(t.category_id || "") !== state.categoryFilter) return false;
      if (q && !`${t.title} ${t.goal}`.toLowerCase().includes(q)) return false;
      return true;
    });
  }

  async function selectTask(tid) {
    state.selectedId = tid;
    state.selectedNode = null;
    state.lastDagSig = "";
    state.wsPath = "";
    state.scopeQ = "";
    state.scopeLimit = 80;
    renderTaskList();
    await loadTaskDetail();
  }

  async function loadTaskScopesOnly() {
    if (!state.selectedId || !currentRoot) return;
    try {
      const qs = new URLSearchParams({ limit: String(state.scopeLimit) });
      if (state.scopeQ.trim()) qs.set("q", state.scopeQ.trim());
      const scRes = await Api.get(`/tasks/${state.selectedId}/scope?${qs.toString()}`, { abortKey: "ms_scopes" });
      state.taskScopes = (scRes && scRes.items) || [];
      state.taskScopeTotal = Number((scRes && scRes.total) ?? state.taskScopes.length);
      renderScopeHost();
    } catch (e) {
      if (e.name !== "AbortError") UI.toast(e.message, "err");
    }
  }

  async function loadTaskDetail() {
    if (!state.selectedId || !currentRoot) {
      renderDetailPane();
      return;
    }
    const tid = state.selectedId;
    try {
      const scQs = new URLSearchParams({ limit: String(state.scopeLimit) });
      if (state.scopeQ.trim()) scQs.set("q", state.scopeQ.trim());
      const [ov, act, rules, scRes] = await Promise.all([
        Api.get(`/tasks/${tid}/graph`, { abortKey: "ms_graph" }),
        Api.get(`/tasks/${tid}/activity?limit=100`, { abortKey: "ms_act" }),
        Api.get(`/tasks/${tid}/guard/rules`, { abortKey: "ms_rules" }),
        Api.get(`/tasks/${tid}/scope?${scQs.toString()}`, { abortKey: "ms_scopes" }),
      ]);
      state.overview = ov;
      state.activity = (act && act.items) || [];
      state.taskRules = (rules && rules.items) || [];
      state.taskScopes = (scRes && scRes.items) || [];
      state.taskScopeTotal = Number((scRes && scRes.total) ?? state.taskScopes.length);
      if (state.subtab === "workspace") {
        await loadWorkspace(state.wsPath);
      } else if (state.subtab === "assets") {
        await loadTaskAssets();
      } else {
        renderDetailPane();
      }
    } catch (e) {
      if (e.name !== "AbortError") UI.toast(e.message, "err");
    }
  }

  async function loadTaskAssets() {
    if (!state.selectedId) return;
    try {
      const res = await Api.get(`/tasks/${state.selectedId}/assets`, { abortKey: "ms_assets" });
      state.taskAssets = (res && res.items) || [];
      renderDetailPane();
    } catch (e) {
      if (e.name !== "AbortError") UI.toast(e.message, "err");
    }
  }

  function scheduleDetailRefresh() {
    if (sseTimer) return;
    sseTimer = setTimeout(() => {
      sseTimer = null;
      loadTaskDetail();
    }, 1500);
  }

  async function loadWorkspace(path = "") {
    if (!state.selectedId) return;
    try {
      const res = await Api.get(
        `/tasks/${state.selectedId}/workspace?path=${encodeURIComponent(path)}&limit=32768`,
        { abortKey: "ms_ws" }
      );
      state.wsPath = path;
      state.wsData = res;
      renderDetailPane();
    } catch (e) {
      if (e.name !== "AbortError") UI.toast(e.message, "err");
    }
  }

  function render() {
    if (!currentRoot) return;
    currentRoot.innerHTML = `
      <div class="section-bar">
        <div class="pills">
          <button class="btn primary sm" id="ms-new">${UI.icon("plus", 14)} 新建任务</button>
          <button class="btn sm" id="ms-cat-tpl">${UI.icon("layers", 14)} 分类与模板</button>
          <button class="btn sm" id="ms-schedules">定时巡检</button>
          <button class="btn sm" id="ms-archives">托管归档库</button>
          <button class="btn sm" id="ms-convos">AI 指挥对话</button>
          <label class="btn sm" style="cursor:pointer">
            ${UI.icon("download", 13)} 导入归档
            <input type="file" id="ms-restore-file" accept=".zst,.sgarch" class="hidden">
          </label>
        </div>
        <div class="muted tnum nowrap" style="font-size:12px">总任务数 ${state.tasks.length}</div>
      </div>

      <div class="split-pane">
        <div class="card">
          <div class="toolbar" style="margin-bottom:8px">
            <input id="ms-search" class="field-grow" placeholder="筛选任务标题或目标..." value="${UI.esc(state.q)}">
          </div>
          <div class="mission-filter-row">
            <select id="ms-st-filter" aria-label="状态筛选">
              <option value="all" ${state.statusFilter === "all" ? "selected" : ""}>全部状态</option>
              <option value="active" ${state.statusFilter === "active" ? "selected" : ""}>活跃中</option>
              <option value="terminal" ${state.statusFilter === "terminal" ? "selected" : ""}>已结束</option>
            </select>
            <select id="ms-cat-filter" aria-label="分类筛选">
              <option value="all" ${state.categoryFilter === "all" ? "selected" : ""}>全部分类</option>
              ${state.categories.map((c) => `<option value="${c.id}" ${state.categoryFilter === String(c.id) ? "selected" : ""}>${UI.esc(UI.clip(c.name, 16))}</option>`).join("")}
            </select>
          </div>
          <div id="ms-batch-bar"></div>
          <div class="mission-list" id="ms-task-list"></div>
        </div>

        <div id="ms-detail-pane"></div>
      </div>`;

    renderTaskBatchBar();
    renderTaskList();
    renderDetailPane();
    wireShellEvents();
  }

  function renderTaskBatchBar() {
    if (!currentRoot) return;
    const bar = currentRoot.querySelector("#ms-batch-bar");
    if (!bar) return;
    const n = state.checkedTaskIds.size;
    if (!n) {
      bar.innerHTML = "";
      return;
    }
    bar.innerHTML = `
      <div class="toolbar" style="margin-bottom:8px;padding:6px 8px;background:var(--bg);border:1px solid var(--border);border-radius:var(--radius-sm)">
        <span class="tnum muted" style="font-size:11.5px">已选 ${n}</span>
        <button class="btn xs ok" data-bctrl="resume">启动</button>
        <button class="btn xs" data-bctrl="pause">暂停</button>
        <button class="btn xs danger" data-bctrl="stop">停止</button>
        <select id="ms-batch-cat" class="sel-xs" style="height:24px;font-size:11.5px" aria-label="批量改分类">
          <option value="">改分类...</option>
          <option value="0">清除分类</option>
          ${state.categories.map((c) => `<option value="${c.id}">${UI.esc(UI.clip(c.name, 14))}</option>`).join("")}
        </select>
        <button class="btn xs ghost" id="ms-batch-clear">清空</button>
      </div>`;
  }

  function renderTaskList() {
    if (!currentRoot) return;
    const box = currentRoot.querySelector("#ms-task-list");
    if (!box) return;
    const tList = filteredTasks();
    box.innerHTML = tList.length
      ? tList
          .map(
            (t) => `
          <div class="mission-item ${t.id === state.selectedId ? "active" : ""}" data-tid="${t.id}" role="button" tabindex="0">
            <div class="mission-item-hd" style="grid-template-columns:auto minmax(0,1fr) auto;gap:6px">
              <input type="checkbox" class="ms-chk" value="${t.id}" ${state.checkedTaskIds.has(t.id) ? "checked" : ""} aria-label="勾选任务 #${t.id}" style="width:auto;height:auto;margin:0">
              <strong class="truncate" title="#${t.id} ${UI.esc(t.title)}">#${t.id} ${UI.esc(t.title)}</strong>
              ${UI.statusBadge(t.status)}
            </div>
            <div class="muted truncate" style="font-size:12px" title="${UI.esc(t.goal)}">${UI.esc(t.goal)}</div>
            <div class="muted tnum" style="font-size:11px">Round ${t.round_no} · 并发 ${t.max_workers}</div>
          </div>`
          )
          .join("")
      : `<div class="empty">暂无匹配任务</div>`;
  }

  function renderDetailPane() {
    if (!currentRoot) return;
    const pane = currentRoot.querySelector("#ms-detail-pane");
    if (!pane) return;
    const curTask = state.tasks.find((t) => t.id === state.selectedId) || null;
    if (!curTask) {
      pane.innerHTML = `<div class="card"><div class="empty">请从左侧选择一个任务，或点击「新建任务」开始自主探索</div></div>`;
      return;
    }

    const ov = state.overview;
    const cov = (ov && ov.coverage) || { scoped_total: 0, tested_total: 0, coverage_pct: 0 };

    pane.innerHTML = `
      <div class="card" style="margin-bottom:12px">
        <div class="card-hd" style="align-items:flex-start">
          <div class="card-hd-copy">
            <div class="toolbar" style="margin-bottom:6px">
              <span class="card-title wrap-any">#${curTask.id} ${UI.esc(curTask.title)}</span>
              ${UI.statusBadge(curTask.status)}
              ${UI.badge(`Round ${ov ? ov.round_no : curTask.round_no}`, "st-muted mono tnum")}
              ${curTask.timeout_seconds ? UI.badge(`超时 ${curTask.timeout_seconds}s`, "st-muted tnum") : ""}
              ${curTask.token_budget ? UI.badge(`预算 ${UI.fmtNum(curTask.token_budget)}`, "st-muted tnum") : ""}
            </div>
            <div class="muted clamp-2" style="font-size:12.5px" title="${UI.esc(curTask.goal)}">${UI.esc(curTask.goal)}</div>
          </div>
          <div class="pills">
            <button class="btn sm ok" data-ctrl="resume">${UI.icon("play", 13)} 启动/恢复</button>
            <button class="btn sm" data-ctrl="pause">${UI.icon("pause", 13)} 暂停</button>
            <button class="btn sm danger" data-ctrl="stop">${UI.icon("square", 13)} 停止</button>
            <button class="btn sm" id="ms-edit-task">编辑</button>
            <button class="btn sm" id="ms-rerun-blocked">重试阻塞</button>
            <button class="btn sm" id="ms-save-arch">存归档</button>
            <button class="btn sm" id="ms-export-arch">导出</button>
            <button class="btn sm danger" id="ms-del-task">删除</button>
          </div>
        </div>
        <div class="toolbar" style="margin-bottom:0">
          <span class="muted nowrap" style="font-size:12px">资产覆盖进度</span>
          <div class="progress-track" style="flex:1;min-width:120px">
            <div class="progress-fill" style="width:${Math.min(100, cov.coverage_pct || 0).toFixed(1)}%"></div>
          </div>
          <span class="mono tnum nowrap" style="font-size:12px">${cov.tested_total || 0} / ${cov.scoped_total || 0} (${(cov.coverage_pct || 0).toFixed(1)}%)</span>
        </div>
      </div>

      <div class="toolbar">
        <div class="seg">
          ${[
            ["graph", "图谱与目标"],
            ["assets", "关联资产"],
            ["activity", "实时轨迹"],
            ["askchat", "问答与指挥"],
            ["workspace", "任务工作区"],
            ["guard", "任务级风控"],
          ]
            .map(([k, label]) => `<button class="${state.subtab === k ? "active" : ""}" data-subtab="${k}">${label}</button>`)
            .join("")}
        </div>
      </div>

      <div id="ms-sub-body"></div>`;

    wireDetailControls(pane, curTask.id);
    const sub = pane.querySelector("#ms-sub-body");
    if (state.subtab === "graph") renderGraphSubtab(sub, curTask);
    else if (state.subtab === "assets") renderAssetsSubtab(sub, curTask.id);
    else if (state.subtab === "activity") renderActivitySubtab(sub);
    else if (state.subtab === "askchat") renderAskChatSubtab(sub, curTask.id);
    else if (state.subtab === "workspace") renderWorkspaceSubtab(sub);
    else if (state.subtab === "guard") renderGuardSubtab(sub, curTask.id);
  }

  function renderAssetsSubtab(sub, tid) {
    sub.innerHTML = `
      <div class="card">
        <div class="card-hd">
          <div class="card-title">任务关联资产 (${state.taskAssets.length})</div>
          <button class="btn sm" id="ma-goto-surface">前往资产库查看全部</button>
        </div>
        <div class="toolbar">
          <input id="ma-ids" class="field-grow" placeholder="输入要关联的资产 ID（逗号分隔，如 10,11,12）">
          <button class="btn sm primary" id="ma-attach">关联资产</button>
        </div>
        ${
          state.taskAssets.length
            ? `<div class="table-wrap"><table class="data-table" style="min-width:680px">
                <colgroup><col style="width:72px"><col style="width:98px"><col><col style="width:140px"><col style="width:180px"><col style="width:76px"></colgroup>
                <thead><tr><th>ID</th><th>类型</th><th>主机 / 路径</th><th>IP:端口</th><th>标题</th><th>操作</th></tr></thead>
                <tbody>
                  ${state.taskAssets
                    .map((a) => {
                      const hostUrl = `${a.proto_or_method ? `${a.proto_or_method}://` : ""}${a.host || ""}${a.path || ""}`;
                      const ipPort = `${a.ip || "-"}${a.port ? `:${a.port}` : ""}`;
                      return `<tr>
                        <td class="mono tnum">#${a.id}</td>
                        <td>${UI.badge(a.kind, "st-muted mono")}</td>
                        <td><span class="cell-clip mono" title="${UI.esc(hostUrl)}">${UI.esc(hostUrl)}</span></td>
                        <td><span class="cell-clip mono tnum" title="${UI.esc(ipPort)}">${UI.esc(ipPort)}</span></td>
                        <td><span class="cell-clip" title="${UI.esc(a.title || "-")}">${UI.esc(a.title || "-")}</span></td>
                        <td><div class="row-actions"><button class="btn xs danger" data-detach-aid="${a.id}">移除</button></div></td>
                      </tr>`;
                    })
                    .join("")}
                </tbody>
              </table></div>`
            : `<div class="empty">当前任务尚未直接挂载资产（可通过资产合集或下方输入资产 ID 挂载）</div>`
        }
      </div>`;

    sub.querySelector("#ma-goto-surface")?.addEventListener("click", () => {
      location.hash = "#/surface";
    });
    sub.querySelector("#ma-attach")?.addEventListener("click", async () => {
      const asset_ids = sub
        .querySelector("#ma-ids")
        .value.split(",")
        .map((s) => Number(s.trim()))
        .filter((n) => Number.isFinite(n) && n > 0);
      if (!asset_ids.length) return UI.toast("请填写有效的资产 ID", "err");
      try {
        const res = await Api.post(`/tasks/${tid}/assets`, { asset_ids });
        UI.toast(`已关联 ${res.added || 0} 条资产`, "ok");
        await loadTaskAssets();
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });
    sub.querySelectorAll("[data-detach-aid]").forEach((btn) => {
      btn.addEventListener("click", async () => {
        try {
          await Api.del(`/tasks/${tid}/assets/${btn.dataset.detachAid}`);
          UI.toast("已移除资产关联", "ok");
          await loadTaskAssets();
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });
  }

  function renderScopeHost() {
    if (!currentRoot) return;
    const host = currentRoot.querySelector("#tsc-chip-host");
    const cnt = currentRoot.querySelector("#tsc-count-label");
    if (cnt) cnt.textContent = `显示 ${UI.fmtNum(state.taskScopes.length)} / 共 ${UI.fmtNum(state.taskScopeTotal)} 条`;
    if (!host) return;
    if (!state.taskScopes.length) {
      host.innerHTML = `<span class="muted">${state.scopeQ.trim() ? "无匹配范围规则" : "尚未绑定局部范围规则"}</span>`;
      return;
    }
    const moreBtn =
      state.taskScopes.length < state.taskScopeTotal && state.scopeLimit < 500
        ? `<button class="btn xs" id="tsc-more">加载更多 (${state.taskScopes.length}/${state.taskScopeTotal})</button>`
        : state.taskScopes.length < state.taskScopeTotal
        ? `<span class="muted" style="font-size:11.5px;align-self:center">请输入关键词精确筛选其余 ${UI.fmtNum(state.taskScopeTotal - state.taskScopes.length)} 条</span>`
        : "";
    host.innerHTML = `
      <div class="scope-list">
        ${state.taskScopes
          .map(
            (s) => `
          <span class="scope-chip" title="${UI.esc(s.kind)}:${UI.esc(s.value)}">
            <span class="scope-chip-txt">${UI.esc(s.kind)}:${UI.esc(s.value)}</span>
            <button class="scope-chip-del" data-del-tsc="${s.id}" aria-label="移除规则">×</button>
          </span>`
          )
          .join("")}
        ${moreBtn}
      </div>`;
  }

  function renderGraphSubtab(sub, curTask) {
    const ov = state.overview || {};
    const goals = ov.goals || [];
    const constraints = ov.constraints || [];
    const sel = state.selectedNode;

    sub.innerHTML = `
      <div class="card" style="margin-bottom:12px;padding:10px">
        <div class="dag-stage" id="ms-dag-stage"></div>
      </div>

      ${
        sel
          ? `
        <div class="card" style="margin-bottom:12px">
          <div class="card-hd">
            <div class="card-title">选中节点 #${sel.id} · ${UI.esc(sel.kind)} (${UI.esc(sel.state)})</div>
            ${
              sel.kind === "intent"
                ? `<div class="pills">
                    <input id="nd-steer-msg" class="field-grow" placeholder="注入纠偏指令...">
                    <button class="btn sm primary" id="nd-steer">纠偏</button>
                    <button class="btn sm" id="nd-rerun">重跑</button>
                    <button class="btn sm danger" id="nd-del">删除意图</button>
                  </div>`
                : ""
            }
          </div>
          <div class="wrap-any" style="margin-bottom:8px"><strong>${UI.esc(sel.summary)}</strong></div>
          <pre class="codebox">${UI.esc(JSON.stringify(sel.payload || {}, null, 2))}</pre>
        </div>`
          : ""
      }

      <div class="two-col-eq">
        <div class="card">
          <div class="card-hd"><div class="card-title">任务子目标 (${goals.length})</div></div>
          <div class="toolbar">
            <input id="mg-sum" class="field-grow" placeholder="新增可验证目标...">
            <input id="mg-cls" class="field-sm" placeholder="类型 (可选)">
            <button class="btn sm primary" id="mg-add">添加</button>
          </div>
          <div class="feed-list">
            ${
              goals.length
                ? goals
                    .map(
                      (g) => `
                  <div class="feed-item">
                    <div class="feed-item-hd" style="margin:0">
                      <div class="feed-item-meta">
                        ${UI.statusBadge(g.state)}
                        <span class="truncate" title="${UI.esc(g.summary)}">${UI.esc(g.summary)}</span>
                      </div>
                      <div class="row-actions">
                        <button class="btn xs" data-edit-goal="${g.id}" data-cur="${UI.esc(g.summary)}">编</button>
                        <button class="btn xs danger" data-del-goal="${g.id}">删</button>
                      </div>
                    </div>
                  </div>`
                    )
                    .join("")
                : `<div class="muted">暂无拆解子目标</div>`
            }
          </div>
        </div>

        <div class="card">
          <div class="card-hd"><div class="card-title">执行约束 (${constraints.length})</div></div>
          <div class="toolbar">
            <select id="mc-kind" class="sel-sm"><option value="deny">deny (禁止)</option><option value="allow">allow (允许)</option></select>
            <input id="mc-text" class="field-grow" placeholder="约束条件文本...">
            <button class="btn sm primary" id="mc-add">添加</button>
          </div>
          <div class="feed-list">
            ${
              constraints.length
                ? constraints
                    .map(
                      (c) => `
                  <div class="feed-item">
                    <div class="feed-item-hd" style="margin:0">
                      <div class="feed-item-meta">
                        ${UI.badge(c.kind, c.kind === "deny" ? "st-danger" : "st-ok")}
                        <span class="truncate" title="${UI.esc(c.text)}">${UI.esc(c.text)}</span>
                      </div>
                      <div class="row-actions">
                        <button class="btn xs" data-edit-con="${c.id}" data-ckind="${UI.esc(c.kind)}" data-ctext="${UI.esc(c.text)}">编</button>
                        <button class="btn xs danger" data-del-con="${c.id}">删</button>
                      </div>
                    </div>
                  </div>`
                    )
                    .join("")
                : `<div class="muted">暂无约束条件</div>`
            }
          </div>
        </div>
      </div>

      <div class="card" style="margin-top:12px">
        <div class="card-hd">
          <div class="card-title">任务范围规则 Scope</div>
          <span class="muted tnum" id="tsc-count-label" style="font-size:12px"></span>
        </div>
        <div class="toolbar">
          <select id="tsc-kind" class="sel-xs"><option value="domain">domain</option><option value="cidr">cidr</option><option value="ip">ip</option><option value="url">url</option></select>
          <input id="tsc-val" class="field-grow" placeholder="新增规则：example.com 或 10.0.0.0/24">
          <button class="btn sm primary" id="tsc-add">添加</button>
          <input id="tsc-q" class="field-sm" placeholder="筛选已有范围..." value="${UI.esc(state.scopeQ)}">
        </div>
        <div id="tsc-chip-host"></div>
      </div>`;

    const stage = sub.querySelector("#ms-dag-stage");
    state.lastDagSig = Graph.signature(ov, sel ? sel.id : null);
    Graph.render(stage, ov, sel ? sel.id : null, (node) => {
      state.selectedNode = node;
      renderDetailPane();
    });
    renderScopeHost();

    sub.querySelector("#tsc-q")?.addEventListener(
      "input",
      UI.debounce((ev) => {
        state.scopeQ = ev.target.value;
        state.scopeLimit = 80;
        loadTaskScopesOnly();
      }, 200)
    );

    sub.querySelector("#tsc-chip-host")?.addEventListener("click", async (ev) => {
      const more = ev.target.closest("#tsc-more");
      if (more) {
        state.scopeLimit = Math.min(500, state.scopeLimit + 120);
        loadTaskScopesOnly();
        return;
      }
      const delBtn = ev.target.closest("[data-del-tsc]");
      if (delBtn) {
        try {
          await Api.del(`/tasks/${curTask.id}/scope/${delBtn.dataset.delTsc}`);
          loadTaskScopesOnly();
        } catch (e) {
          UI.toast(e.message, "err");
        }
      }
    });

    sub.querySelector("#mg-add")?.addEventListener("click", async () => {
      const summary = sub.querySelector("#mg-sum").value.trim();
      const vulnclass = sub.querySelector("#mg-cls").value.trim();
      if (!summary) return;
      try {
        await Api.post(`/tasks/${curTask.id}/goals`, { summary, vulnclass });
        UI.toast("目标已添加", "ok");
        await loadTaskDetail();
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    sub.querySelectorAll("[data-edit-goal]").forEach((btn) => {
      btn.addEventListener("click", async () => {
        const next = window.prompt("编辑子目标", btn.dataset.cur || "");
        if (!next || !next.trim()) return;
        try {
          await Api.patch(`/tasks/${curTask.id}/goals/${btn.dataset.editGoal}`, { summary: next.trim() });
          UI.toast("目标已更新", "ok");
          await loadTaskDetail();
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });

    sub.querySelectorAll("[data-del-goal]").forEach((btn) => {
      btn.addEventListener("click", async () => {
        try {
          await Api.del(`/tasks/${curTask.id}/goals/${btn.dataset.delGoal}`);
          UI.toast("目标已移除", "ok");
          await loadTaskDetail();
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });

    sub.querySelector("#mc-add")?.addEventListener("click", async () => {
      const kind = sub.querySelector("#mc-kind").value;
      const text = sub.querySelector("#mc-text").value.trim();
      if (!text) return;
      try {
        await Api.post(`/tasks/${curTask.id}/constraints`, { kind, text });
        UI.toast("约束已添加", "ok");
        await loadTaskDetail();
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    sub.querySelectorAll("[data-edit-con]").forEach((btn) => {
      btn.addEventListener("click", async () => {
        const next = window.prompt("编辑约束内容", btn.dataset.ctext || "");
        if (!next || !next.trim()) return;
        try {
          await Api.patch(`/tasks/${curTask.id}/constraints/${btn.dataset.editCon}`, {
            kind: btn.dataset.ckind || "deny",
            text: next.trim(),
          });
          UI.toast("约束已更新", "ok");
          await loadTaskDetail();
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });

    sub.querySelectorAll("[data-del-con]").forEach((btn) => {
      btn.addEventListener("click", async () => {
        try {
          await Api.del(`/tasks/${curTask.id}/constraints/${btn.dataset.delCon}`);
          UI.toast("约束已删除", "ok");
          await loadTaskDetail();
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });

    sub.querySelector("#tsc-add")?.addEventListener("click", async () => {
      const kind = sub.querySelector("#tsc-kind").value;
      const value = sub.querySelector("#tsc-val").value.trim();
      if (!value) return;
      try {
        await Api.post(`/tasks/${curTask.id}/scope`, { kind, value });
        UI.toast("任务范围已添加", "ok");
        sub.querySelector("#tsc-val").value = "";
        await loadTaskScopesOnly();
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    if (sel && sel.kind === "intent") {
      sub.querySelector("#nd-steer")?.addEventListener("click", async () => {
        const message = sub.querySelector("#nd-steer-msg").value.trim();
        if (!message) return;
        try {
          const r = await Api.post(`/tasks/${curTask.id}/intents/${sel.id}/steer`, { message });
          UI.toast(r.delivered ? "纠偏指令已送达运行中 Worker" : "Worker 当前未运行或已结束", "ok");
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
      sub.querySelector("#nd-rerun")?.addEventListener("click", async () => {
        try {
          await Api.post(`/tasks/${curTask.id}/intents/${sel.id}/rerun`, {});
          UI.toast("意图已重置为待执行", "ok");
          await loadTaskDetail();
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
      sub.querySelector("#nd-del")?.addEventListener("click", async () => {
        try {
          await Api.del(`/tasks/${curTask.id}/intents/${sel.id}?reason=console_delete`);
          UI.toast("意图已软删除", "ok");
          state.selectedNode = null;
          await loadTaskDetail();
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    }
  }

  function renderActivitySubtab(sub) {
    sub.innerHTML = `
      <div class="card">
        <div class="card-hd">
          <div class="card-title">执行轨迹与工具调用 (${state.activity.length})</div>
          <label class="check-row"><input type="checkbox" id="act-err-only"> 仅看错误</label>
        </div>
        <div class="feed-list" id="act-list" style="max-height:520px"></div>
      </div>`;

    const drawAct = (errOnly) => {
      const box = sub.querySelector("#act-list");
      const items = state.activity.filter((a) => !errOnly || a.is_error);
      box.innerHTML = items.length
        ? items
            .map(
              (a) => `
            <div class="feed-item">
              <div class="feed-item-hd">
                <div class="feed-item-meta">
                  ${UI.badge(a.kind, a.is_error ? "st-danger mono" : "st-muted mono", a.kind)}
                  <strong class="mono truncate">${UI.esc(a.worker)}</strong>
                  ${a.tool ? `<code class="mono muted truncate">${UI.esc(a.tool)}</code>` : ""}
                </div>
                <span class="muted tnum nowrap" style="font-size:11.5px">${a.input_tokens + a.output_tokens} tok · ${UI.fmtTime(a.created_at)}</span>
              </div>
              <div class="wrap-any">${UI.esc(a.summary)}</div>
              ${a.detail ? `<pre class="codebox" style="margin-top:6px;max-height:140px">${UI.esc(a.detail)}</pre>` : ""}
            </div>`
            )
            .join("")
        : `<div class="empty">暂无轨迹日志</div>`;
    };

    drawAct(false);
    sub.querySelector("#act-err-only")?.addEventListener("change", (ev) => drawAct(ev.target.checked));
  }

  function renderAskChatSubtab(sub, tid) {
    const key = `${tid}:${state.chatMode}`;
    const msgs = state.chatHistory.get(key) || [];
    sub.innerHTML = `
      <div class="card">
        <div class="card-hd">
          <div class="seg">
            <button class="${state.chatMode === "ask" ? "active" : ""}" data-cmode="ask">旁路只读提问 (/ask)</button>
            <button class="${state.chatMode === "chat" ? "active" : ""}" data-cmode="chat">主控指挥 (/chat)</button>
          </div>
          <span class="muted" style="font-size:12px">${
            state.chatMode === "ask"
              ? "读取图谱快照只读作答，不阻塞正在执行的 Worker"
              : "可直接调用 MainAgent 写入目标/约束/派发意图"
          }</span>
        </div>
        <div class="chat-box" id="ac-box">
          ${
            msgs.length
              ? msgs
                  .map(
                    (m) => `
                  <div class="chat-msg ${m.role === "user" ? "user" : "bot"}">
                    ${m.role === "user" ? UI.esc(m.text) : UI.renderMarkdownSafe(m.text)}
                  </div>`
                  )
                  .join("")
              : `<div class="empty">输入问题或指令开始交互（需先在「安全管控与平台」配置 LLM）</div>`
          }
        </div>
        <div class="toolbar" style="margin-top:10px;margin-bottom:0">
          <input id="ac-input" class="field-grow" placeholder="${state.chatMode === "ask" ? "询问当前覆盖率、失败原因或关键发现..." : "下达主控指挥指令..."}">
          <button class="btn primary" id="ac-send">发送</button>
        </div>
      </div>`;

    sub.querySelectorAll("[data-cmode]").forEach((b) => {
      b.addEventListener("click", () => {
        state.chatMode = b.dataset.cmode;
        renderAskChatSubtab(sub, tid);
      });
    });

    const doSend = async () => {
      const inp = sub.querySelector("#ac-input");
      const text = inp.value.trim();
      if (!text) return;
      inp.value = "";
      const list = state.chatHistory.get(key) || [];
      list.push({ role: "user", text });
      state.chatHistory.set(key, list);
      renderAskChatSubtab(sub, tid);

      try {
        const res =
          state.chatMode === "ask"
            ? await Api.post(`/tasks/${tid}/ask`, { question: text })
            : await Api.post(`/tasks/${tid}/chat`, { message: text });
        list.push({ role: "bot", text: res.answer || res.reply || "(空响应)" });
      } catch (e) {
        list.push({ role: "bot", text: `错误: ${e.message}` });
      }
      renderAskChatSubtab(sub, tid);
    };

    sub.querySelector("#ac-send")?.addEventListener("click", doSend);
    sub.querySelector("#ac-input")?.addEventListener("keydown", (ev) => {
      if (shouldSendChatKey(ev)) {
        ev.preventDefault();
        doSend();
      }
    });
  }

  function renderWorkspaceSubtab(sub) {
    const d = state.wsData || { kind: "dir", entries: [] };
    const parts = state.wsPath ? state.wsPath.split("/").filter(Boolean) : [];
    const crumbs = [`<button class="btn sm" data-wspath="">根目录</button>`];
    let acc = "";
    for (const p of parts) {
      acc = acc ? `${acc}/${p}` : p;
      crumbs.push(`<span class="muted">/</span><button class="btn sm" data-wspath="${UI.esc(acc)}">${UI.esc(UI.clip(p, 24))}</button>`);
    }

    sub.innerHTML = `
      <div class="card">
        <div class="card-hd">
          <div class="toolbar" style="margin:0">${crumbs.join("")}</div>
          <div class="pills">
            <label class="btn sm" style="cursor:pointer">
              ${UI.icon("download", 13)} 上传到 uploads/
              <input type="file" id="ws-upload-file" class="hidden">
            </label>
            <button class="btn sm primary" id="ws-new-file">${UI.icon("plus", 13)} 新建 / 写入文件</button>
          </div>
        </div>
        ${
          d.kind === "file"
            ? `
            <div class="toolbar">
              <span class="mono muted truncate">${UI.esc(state.wsPath)} (${UI.fmtBytes(d.total_bytes)}${d.truncated ? ", 已截断" : ""})</span>
              <div class="spacer"></div>
              <button class="btn sm primary" id="ws-save-file">保存修改</button>
            </div>
            <textarea id="ws-editor" style="min-height:280px">${UI.esc(d.content || "")}</textarea>`
            : d.entries && d.entries.length
            ? `<div class="table-wrap"><table class="data-table" style="min-width:520px">
                <colgroup><col><col style="width:90px"><col style="width:110px"></colgroup>
                <thead><tr><th>名称</th><th>类型</th><th>大小</th></tr></thead>
                <tbody>
                  ${d.entries
                    .map((en) => {
                      const next = state.wsPath ? `${state.wsPath}/${en.name}` : en.name;
                      return `<tr class="clickable" data-wspath="${UI.esc(next)}">
                        <td><span class="cell-clip mono" title="${UI.esc(en.name)}">${en.is_dir ? UI.icon("folder", 14) : UI.icon("file", 14)} ${UI.esc(en.name)}</span></td>
                        <td class="muted">${en.is_dir ? "目录" : "文件"}</td>
                        <td class="tnum muted nowrap">${en.is_dir ? "-" : UI.fmtBytes(en.size)}</td>
                      </tr>`;
                    })
                    .join("")}
                </tbody>
              </table></div>`
            : `<div class="empty">当前任务沙箱目录为空（路径逃逸已被后端 canonicalize 阻断）</div>`
        }
      </div>`;

    sub.querySelectorAll("[data-wspath]").forEach((el) => {
      el.addEventListener("click", () => loadWorkspace(el.dataset.wspath));
    });

    sub.querySelector("#ws-save-file")?.addEventListener("click", async () => {
      const content = sub.querySelector("#ws-editor").value;
      try {
        await Api.post(`/tasks/${state.selectedId}/workspace`, { path: state.wsPath, content });
        UI.toast("文件已保存", "ok");
        await loadWorkspace(state.wsPath);
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    sub.querySelector("#ws-upload-file")?.addEventListener("change", async (ev) => {
      const file = ev.target.files && ev.target.files[0];
      if (!file) return;
      try {
        const content = await file.text();
        const r = await Api.post("/chat/upload", {
          task_id: state.selectedId,
          filename: file.name,
          content,
        });
        UI.toast(`已上传至 ${r.path}`, "ok");
        await loadWorkspace("uploads");
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    sub.querySelector("#ws-new-file")?.addEventListener("click", () => {
      UI.openModal({
        title: "写入任务沙箱文件",
        bodyHtml: `
          <label class="field">相对路径<input id="ws-m-path" placeholder="如 notes/poc.py"></label>
          <label class="field" style="margin-top:10px">文件内容<textarea id="ws-m-body" style="min-height:140px"></textarea></label>
        `,
        actionsHtml: `<button class="btn primary" id="ws-m-save">写入</button>`,
        onMount: (root) => {
          root.querySelector("#ws-m-save")?.addEventListener("click", async () => {
            const path = root.querySelector("#ws-m-path").value.trim();
            const content = root.querySelector("#ws-m-body").value;
            if (!path) return;
            try {
              await Api.post(`/tasks/${state.selectedId}/workspace`, { path, content });
              UI.closeOverlay();
              UI.toast("文件写入成功", "ok");
              await loadWorkspace(path);
            } catch (e) {
              UI.toast(e.message, "err");
            }
          });
        },
      });
    });
  }

  function renderGuardSubtab(sub, tid) {
    sub.innerHTML = `
      <div class="card">
        <div class="card-hd"><div class="card-title">任务级 Guard 拦截规则 (${state.taskRules.length})</div></div>
        <div class="form-grid" style="margin-bottom:12px">
          <input id="tg-name" placeholder="规则名称">
          <select id="tg-target"><option value="tool_input">tool_input</option><option value="shell_command">shell_command</option><option value="tool_name">tool_name</option></select>
          <select id="tg-type"><option value="string">string</option><option value="regex">regex</option></select>
          <input id="tg-pat" placeholder="匹配模式 (如 nmap -p-)">
          <select id="tg-act"><option value="deny">deny</option><option value="ask">ask</option><option value="allow">allow</option></select>
          <button class="btn primary" id="tg-add">添加任务规则</button>
        </div>
        ${
          state.taskRules.length
            ? `<div class="table-wrap"><table class="data-table" style="min-width:600px">
                <colgroup><col style="width:160px"><col><col style="width:92px"><col style="width:84px"></colgroup>
                <thead><tr><th>名称</th><th>目标 / 模式</th><th>动作</th><th>操作</th></tr></thead>
                <tbody>
                  ${state.taskRules
                    .map(
                      (r) => `<tr>
                        <td><span class="cell-clip" title="${UI.esc(r.name)}">${UI.esc(r.name)}</span></td>
                        <td><span class="cell-clip mono" title="${UI.esc(`${r.match_target} · ${r.match_type}: ${r.pattern}`)}">${UI.esc(r.match_target)} · ${UI.esc(r.match_type)}: ${UI.esc(r.pattern)}</span></td>
                        <td>${UI.statusBadge(r.action)}</td>
                        <td><div class="row-actions"><button class="btn xs danger" data-del-tr="${r.id}">删除</button></div></td>
                      </tr>`
                    )
                    .join("")}
                </tbody>
              </table></div>`
            : `<div class="empty">当前任务未配置额外局部风控规则</div>`
        }
      </div>`;

    sub.querySelector("#tg-add")?.addEventListener("click", async () => {
      const body = {
        name: sub.querySelector("#tg-name").value.trim(),
        match_target: sub.querySelector("#tg-target").value,
        match_type: sub.querySelector("#tg-type").value,
        pattern: sub.querySelector("#tg-pat").value.trim(),
        action: sub.querySelector("#tg-act").value,
        message: "任务级规则命中",
      };
      if (!body.name || !body.pattern) return UI.toast("请填写名称和模式", "err");
      try {
        await Api.post(`/tasks/${tid}/guard/rules`, body);
        UI.toast("任务级规则已生效", "ok");
        await loadTaskDetail();
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    sub.querySelectorAll("[data-del-tr]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          await Api.del(`/tasks/${tid}/guard/rules/${b.dataset.delTr}`);
          UI.toast("规则已删除", "ok");
          await loadTaskDetail();
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });
  }

  function wireShellEvents() {
    currentRoot.querySelector("#ms-new")?.addEventListener("click", () => {
      openNewTaskModal(async (id) => {
        await loadTasks(id);
      });
    });
    currentRoot.querySelector("#ms-cat-tpl")?.addEventListener("click", openCategoriesTemplatesDrawer);
    currentRoot.querySelector("#ms-schedules")?.addEventListener("click", openSchedulesDrawer);
    currentRoot.querySelector("#ms-archives")?.addEventListener("click", openArchivesDrawer);
    currentRoot.querySelector("#ms-convos")?.addEventListener("click", openConversationsDrawer);

    currentRoot.querySelector("#ms-restore-file")?.addEventListener("change", async (ev) => {
      const file = ev.target.files && ev.target.files[0];
      if (!file) return;
      try {
        const buf = new Uint8Array(await file.arrayBuffer());
        const t = await Api.post("/tasks/restore", buf, {
          rawBody: true,
          headers: { "Content-Type": "application/octet-stream" },
        });
        UI.toast(`归档恢复成功 -> 任务 #${t.id}`, "ok");
        await loadTasks(t.id);
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    currentRoot.querySelector("#ms-search")?.addEventListener(
      "input",
      UI.debounce((ev) => {
        state.q = ev.target.value;
        renderTaskList();
      }, 150)
    );
    currentRoot.querySelector("#ms-st-filter")?.addEventListener("change", (ev) => {
      state.statusFilter = ev.target.value;
      renderTaskList();
    });
    currentRoot.querySelector("#ms-cat-filter")?.addEventListener("change", (ev) => {
      state.categoryFilter = ev.target.value;
      renderTaskList();
    });

    currentRoot.querySelector("#ms-task-list")?.addEventListener("change", (ev) => {
      if (!ev.target.classList.contains("ms-chk")) return;
      const tid = Number(ev.target.value);
      if (ev.target.checked) state.checkedTaskIds.add(tid);
      else state.checkedTaskIds.delete(tid);
      renderTaskBatchBar();
    });

    currentRoot.querySelector("#ms-task-list")?.addEventListener("click", (ev) => {
      if (ev.target.classList.contains("ms-chk")) return;
      const item = ev.target.closest("[data-tid]");
      if (item) selectTask(Number(item.dataset.tid));
    });

    currentRoot.querySelector("#ms-batch-bar")?.addEventListener("click", async (ev) => {
      const bCtrl = ev.target.closest("[data-bctrl]");
      if (bCtrl) {
        const ids = Array.from(state.checkedTaskIds);
        if (!ids.length) return;
        try {
          await Api.post("/tasks/control/batch", { ids, action: bCtrl.dataset.bctrl });
          UI.toast(`已对 ${ids.length} 个任务执行 ${bCtrl.dataset.bctrl}`, "ok");
          state.checkedTaskIds.clear();
          await loadTasks(state.selectedId);
        } catch (e) {
          UI.toast(e.message, "err");
        }
        return;
      }
      if (ev.target.closest("#ms-batch-clear")) {
        state.checkedTaskIds.clear();
        renderTaskBatchBar();
        renderTaskList();
      }
    });

    currentRoot.querySelector("#ms-batch-bar")?.addEventListener("change", async (ev) => {
      if (ev.target.id !== "ms-batch-cat" || !ev.target.value) return;
      const task_ids = Array.from(state.checkedTaskIds);
      const raw = Number(ev.target.value);
      try {
        await Api.post("/tasks/category/batch", { task_ids, category_id: raw === 0 ? null : raw });
        UI.toast("批量分类已更新", "ok");
        state.checkedTaskIds.clear();
        await loadTasks(state.selectedId);
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });
  }

  function wireDetailControls(pane, tid) {
    pane.querySelectorAll("[data-subtab]").forEach((btn) => {
      btn.addEventListener("click", () => {
        state.subtab = btn.dataset.subtab;
        if (state.subtab === "workspace") loadWorkspace(state.wsPath);
        else if (state.subtab === "assets") loadTaskAssets();
        else renderDetailPane();
      });
    });

    pane.querySelectorAll("[data-ctrl]").forEach((btn) => {
      btn.addEventListener("click", async () => {
        try {
          await Api.post(`/tasks/${tid}/control`, { action: btn.dataset.ctrl });
          UI.toast(`操作 ${btn.dataset.ctrl} 已执行`, "ok");
          await loadTasks(tid);
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });

    pane.querySelector("#ms-rerun-blocked")?.addEventListener("click", async () => {
      try {
        const r = await Api.post(`/tasks/${tid}/intents/rerun-blocked`, {});
        UI.toast(`已重新入队 ${r.rerun_count || 0} 个阻塞意图`, "ok");
        await loadTaskDetail();
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    pane.querySelector("#ms-edit-task")?.addEventListener("click", () => {
      const cur = state.tasks.find((t) => t.id === tid);
      if (cur) openEditTaskModal(cur);
    });

    pane.querySelector("#ms-save-arch")?.addEventListener("click", async () => {
      try {
        const meta = await Api.post(`/tasks/${tid}/archive-save`, {});
        UI.toast(`已保存到托管归档库 #${meta.id}`, "ok");
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    pane.querySelector("#ms-export-arch")?.addEventListener("click", async () => {
      try {
        await Api.download(`/tasks/${tid}/archive`, `safeguard-task-${tid}.sgarch.zst`, { method: "POST" });
        UI.toast("归档已导出 (.sgarch.zst)", "ok");
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    pane.querySelector("#ms-del-task")?.addEventListener("click", async () => {
      if (!window.confirm(`确认停止并永久删除任务 #${tid}？`)) return;
      try {
        await Api.del(`/tasks/${tid}`);
        UI.toast(`任务 #${tid} 已删除`, "ok");
        state.selectedId = null;
        state.overview = null;
        await loadTasks();
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });
  }

  async function loadTasks(preferId = null) {
    if (!currentRoot) return;
    try {
      const [res, catRes, lmRes] = await Promise.all([
        Api.get("/tasks", { abortKey: "ms_list" }),
        Api.get("/task-categories", { abortKey: "ms_cats" }),
        Api.get("/llm/profiles", { abortKey: "ms_llms" }),
      ]);
      state.tasks = (res && res.items) || [];
      state.categories = (catRes && catRes.items) || [];
      state.llmProfiles = (lmRes && lmRes.items) || [];
      if (preferId && state.tasks.some((t) => t.id === preferId)) {
        state.selectedId = preferId;
      } else if (!state.selectedId || !state.tasks.some((t) => t.id === state.selectedId)) {
        state.selectedId = state.tasks[0] ? state.tasks[0].id : null;
      }
      render();
      await loadTaskDetail();
    } catch (e) {
      if (e.name !== "AbortError") UI.toast(e.message, "err");
    }
  }

  function mount(root, params) {
    currentRoot = root;
    const reqTid = params && params.get("task") ? Number(params.get("task")) : null;
    root.innerHTML = `<div class="card">${UI.skeleton(6)}</div>`;
    loadTasks(reqTid);
    if (unsubSse) unsubSse();
    unsubSse = Api.sse.subscribe((events) => {
      if (!state.selectedId || !events.length) return;
      const latest = events[0];
      if (latest.task_id === state.selectedId && ["activity", "task_status", "finding_created"].includes(latest.type)) {
        scheduleDetailRefresh();
      }
    });
    return () => {
      if (unsubSse) unsubSse();
      unsubSse = null;
      clearTimeout(sseTimer);
      sseTimer = null;
      currentRoot = null;
    };
  }

  return { mount, openNewTaskModal, refresh: loadTasks };
})();
