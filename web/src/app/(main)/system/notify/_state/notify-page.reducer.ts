import {
  createRequests,
  isRequestAction,
  type RequestAction,
  type Requests,
  requestReducer,
} from "@/lib/reducers/request";
import { setSlice } from "@/lib/reducers/slice";
import type { NotificationChannel, NotificationMeta } from "@/lib/types";

import type { ChannelForm } from "../_components/channel-fields";

export type ChannelEditor = {
  open: boolean;
  /** Channel being edited; null = adding a new one. */
  editing: NotificationChannel | null;
  form: ChannelForm;
  invalidated?: boolean;
};

export type GlobalSettings = {
  baseURL: string;
  digestMin: string;
  /** Render limits from the same notification snapshot as the revision. */
  summaryMax: string;
  assetsMax: string;
};

export type NotifyRequestKey = "save" | "test" | "globalSave";

export type NotifyPageState = {
  meta: NotificationMeta | null;
  channels: NotificationChannel[];
  editor: ChannelEditor;
  globals: GlobalSettings;
  draftRevision?: string;
  requests: Requests<NotifyRequestKey>;
};

export type NotifyPageAction =
  | RequestAction<NotifyRequestKey>
  | { type: "metaLoaded"; meta: NotificationMeta; accepted?: "save" | "toggle" }
  | { type: "resetGlobals" }
  | { type: "invalidateChannel"; channel: NotificationChannel }
  | { type: "channelsLoaded"; channels: NotificationChannel[] }
  | { type: "newChannelOpened"; form: ChannelForm }
  | { type: "editChannelOpened"; channel: NotificationChannel }
  | { type: "editorOpenChanged"; open: boolean }
  | { type: "formFieldChanged"; patch: Partial<ChannelForm> }
  | { type: "formConfigChanged"; key: string; value: unknown }
  | { type: "globalsChanged"; patch: Partial<GlobalSettings> }
  | { type: "pushToggled"; enabled: boolean };

export function notificationGlobals(meta: NotificationMeta): GlobalSettings {
  return {
    baseURL: meta.public_base_url,
    digestMin: meta.digest_interval_min,
    summaryMax: String(meta.summary_max_runes),
    assetsMax: String(meta.assets_max_shown),
  };
}

export function validGlobalLimits(fields: GlobalSettings) {
  return {
    digestMin: validDecimal(fields.digestMin, 1, 1440),
    summaryMax: validDecimal(fields.summaryMax, 0, 4000),
    assetsMax: validDecimal(fields.assetsMax, 0, 50),
  };
}

export function validDecimal(raw: string, min: number, max: number): boolean {
  return /^\d+$/.test(raw) && Number(raw) >= min && Number(raw) <= max;
}

/** `emptyForm` lives with the channel field table (which needs i18n), so the page passes the initial form in. */
export function initNotifyPageState(form: ChannelForm): NotifyPageState {
  return {
    meta: null,
    channels: [],
    editor: { open: false, editing: null, form },
    globals: { baseURL: "", digestMin: "", summaryMax: "", assetsMax: "" },
    requests: createRequests(["save", "test", "globalSave"]),
  };
}

function formFromChannel(ch: NotificationChannel): ChannelForm {
  // filter is a Go struct on the backend and always serializes as an object (never null), so no fallback is needed.
  const f = ch.filter;
  return {
    name: ch.name,
    kind: ch.kind,
    mode: ch.mode,
    enabled: ch.enabled,
    ratePerMin: String(ch.rate_per_min),
    // Credentials in the backend-echoed config are masked values; put them into the form as-is and send them back
    // as-is on submit, which tells the backend to keep the stored values.
    config: { ...ch.config },
    minSeverity: f.min_severity ?? "",
    includeText: (f.vulnclass_include ?? []).join("\n"),
    excludeText: (f.vulnclass_exclude ?? []).join("\n"),
    taskIDsText: (f.task_ids ?? []).join(","),
    assetIDsText: (f.asset_ids ?? []).join(","),
    onStatusChange: f.on_status_change ?? false,
  };
}

export function notifyPageReducer(state: NotifyPageState, action: NotifyPageAction): NotifyPageState {
  if (isRequestAction<NotifyRequestKey>(action)) {
    return setSlice(state, "requests", requestReducer(state.requests, action));
  }
  switch (action.type) {
    case "metaLoaded": {
      const meta = action.meta;
      if (state.draftRevision && action.accepted !== "save") {
        const previous = state.meta;
        const onlyMasterChanged =
          action.accepted === "toggle" &&
          previous &&
          previous.settings_revision === state.draftRevision &&
          previous.public_base_url === meta.public_base_url &&
          previous.digest_interval_min === meta.digest_interval_min &&
          previous.summary_max_runes === meta.summary_max_runes &&
          previous.assets_max_shown === meta.assets_max_shown;
        return { ...state, meta, draftRevision: onlyMasterChanged ? meta.settings_revision : state.draftRevision };
      }
      return { ...state, meta, draftRevision: undefined, globals: notificationGlobals(meta) };
    }
    case "resetGlobals":
      return state.meta ? { ...state, draftRevision: undefined, globals: notificationGlobals(state.meta) } : state;
    case "invalidateChannel":
      return state.editor.editing === action.channel
        ? { ...state, editor: { ...state.editor, invalidated: true } }
        : state;
    case "channelsLoaded":
      return { ...state, channels: action.channels };
    case "newChannelOpened":
      return { ...state, editor: { open: true, editing: null, form: action.form } };
    case "editChannelOpened":
      return { ...state, editor: { open: true, editing: action.channel, form: formFromChannel(action.channel) } };
    case "editorOpenChanged":
      if (action.open === state.editor.open) return state;
      return { ...state, editor: { ...state.editor, open: action.open } };
    case "formFieldChanged":
      return { ...state, editor: { ...state.editor, form: { ...state.editor.form, ...action.patch } } };
    case "formConfigChanged": {
      const { form } = state.editor;
      return {
        ...state,
        editor: { ...state.editor, form: { ...form, config: { ...form.config, [action.key]: action.value } } },
      };
    }
    case "globalsChanged":
      return {
        ...state,
        draftRevision: state.draftRevision ?? state.meta?.settings_revision,
        globals: { ...state.globals, ...action.patch },
      };
    case "pushToggled":
      return state.meta ? { ...state, meta: { ...state.meta, enabled: action.enabled } } : state;
  }
}
