import { computed, onBeforeUnmount, ref, shallowRef, watch, type Ref } from "vue";
import { apiRequest } from "../../../api/http";
import { standardModelsApi } from "../../../api/standardModels";
import { copyStandardModel, standardFieldLabel, isOfficialURL } from "../../../api/standardModels.contract";
import { applyModelNotes, modelNotes, type ModelNotes } from "../../../api/standardModelEditor";
import { matchesPrefill, mergePrefill, prefillInput, prefillStats, priceScope, type AutomaticValues, type PrefillGroup, type PrefillChoice, type PrefillSuggestion, type PrefillTask } from "../../../api/standardModelPrefill";
import type { StandardModelData, StandardModelDTO, StandardPrice } from "../../../api/standardModels.types";

const endpoint = "/internal/model-capture/prefill";
const sections: Record<keyof ModelNotes, PrefillGroup[]> = {
  modalities: ["input_modalities", "output_modalities"], capacity: ["capacity"],
  api: ["api_access"], lifecycle: ["lifecycle"], abilities: ["abilities"],
};
const noteKeys = Object.keys(sections) as (keyof ModelNotes)[];
const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

function pause(signal: AbortSignal) {
  return new Promise<void>(resolve => {
    const done = () => { clearTimeout(timer); signal.removeEventListener("abort", done); resolve(); };
    const timer = setTimeout(done, 1500);
    signal.addEventListener("abort", done);
  });
}

export function useModelPrefill(
  draft: Ref<StandardModelData>, notes: Ref<ModelNotes>, primary: Ref<string>,
  current: Ref<StandardModelDTO | undefined>, prices: () => StandardPrice[] | undefined,
  openExisting: (model: StandardModelDTO) => void,
) {
  const ready = computed(() => !!prefillInput(draft.value, primary.value));
  const running = ref(false), message = ref(""), completed = ref(false), existing = ref("");
  const choices = ref<PrefillChoice[]>([]), suggestions = ref<PrefillSuggestion[]>([]);
  const links = ref<string[]>([]), issues = ref<string[]>([]), unavailable = ref<string[]>([]), canUndo = ref(false);
  const automatic = shallowRef<AutomaticValues>(new Map());
  const written = ref(new Set<string>());
  let retryTask: string | undefined, selected: PrefillChoice | undefined;
  let request: AbortController | undefined, remote: StandardModelData | undefined;
  let writing = false;
  const protectedPriceScopes = new Set<string>();
  const protectedGroups = new Set<PrefillGroup>(), filled = new Set<PrefillGroup>();

  function snapshot() {
    const model = copyStandardModel(draft.value);
    let invalidUnits = false;
    try { model.price_items = prices() ?? model.price_items; }
    catch { invalidUnits = true; }
    return { model, invalidUnits, notes: { ...notes.value }, primary: primary.value, automatic: automatic.value };
  }
  type Snapshot = ReturnType<typeof snapshot>;
  let undoTo: Snapshot | undefined, after: Snapshot | undefined;

  // Parse sections independently so one unfinished edit cannot block the other groups.
  function draftValues(live: Snapshot) {
    const model = copyStandardModel(live.model);
    const invalid = new Set<PrefillGroup>();
    if (live.invalidUnits) invalid.add("price_items");
    if (live.primary.trim()) model.sources[0] = { ...(model.sources[0] || { label: "官方资料", source_kind: "OFFICIAL_DOCS" }), url: live.primary.trim() };
    else model.sources.shift();
    const before = modelNotes(model);
    for (const section of noteKeys) {
      if (live.notes[section] === before[section]) continue;
      try {
        const parsed = applyModelNotes(model, { ...modelNotes(model), [section]: live.notes[section] });
        for (const key of sections[section]) Object.assign(model, { [key]: parsed[key] });
      } catch {
        for (const key of sections[section]) invalid.add(key);
      }
    }
    for (const key of invalid) Object.assign(model, { [key]: [] });
    return { model, invalid };
  }
  const stats = computed(() => prefillStats(draftValues(snapshot()).model, automatic.value, written.value));

  function cancel() {
    request?.abort();
    running.value = false;
  }
  function begin() {
    cancel();
    remote = undoTo = after = undefined;
    protectedGroups.clear(); protectedPriceScopes.clear(); filled.clear();
    message.value = existing.value = ""; choices.value = []; suggestions.value = []; links.value = []; issues.value = [];
    canUndo.value = completed.value = false;
    unavailable.value = [];
    written.value.clear();
  }
  function reset() {
    if (writing) return;
    begin();
    automatic.value = new Map();
  }
  watch(() => [draft.value.company, draft.value.name, draft.value.official_id, primary.value],
    (now, old) => {
      if (writing || same(now, old)) return;
      if (!canUndo.value) return reset();
      if (running.value) return undo();
      // Invalidate stale results, retaining the undo target for fields the employee left alone.
      cancel();
      remote = undefined;
      existing.value = message.value = "";
      choices.value = []; suggestions.value = []; links.value = []; issues.value = [];
      completed.value = false;
    }, { flush: "sync" });
  onBeforeUnmount(cancel);

  // One undo target per run. Rebase it only on employee changes between two writes.
  function retainEdits(live: Snapshot, previous: Snapshot) {
    if (!undoTo) return;
    for (const key of ["company", "name", "official_id", "model_type"] as const) {
      if (live.model[key] !== previous.model[key]) {
        protectedGroups.add(key);
        undoTo.model[key] = live.model[key];
      }
    }
    if (live.primary !== previous.primary) undoTo.primary = live.primary;
    for (const section of noteKeys) {
      if (live.notes[section] === previous.notes[section]) continue;
      undoTo.notes[section] = live.notes[section];
      for (const key of sections[section]) {
        protectedGroups.add(key);
        Object.assign(undoTo.model, { [key]: live.model[key] });
      }
    }
    if (!same(live.model.sources, previous.model.sources)) {
      protectedGroups.add("sources");
      undoTo.model.sources = live.model.sources;
      undoTo.primary = live.primary;
    }
    if (live.invalidUnits || same(live.model.price_items, previous.model.price_items)) return;
    const current = live.model.price_items, old = previous.model.price_items;
    for (const row of old) if (!current.some(item => same(item, row))) protectedPriceScopes.add("price." + priceScope(row));
    const removed = old.filter(row => !current.some(item => item.item_key === row.item_key));
    const rows = undoTo.model.price_items.filter(row => !removed.some(item => item.item_key === row.item_key));
    for (const row of current) {
      if (old.some(item => same(item, row))) continue;
      protectedPriceScopes.add("price." + priceScope(row));
      const index = rows.findIndex(item => item.item_key === row.item_key);
      if (index < 0) rows.push(row);
      else rows[index] = row;
    }
    undoTo.model.price_items = rows;
  }

  function fill(accept?: string) {
    if (!remote || !after || !undoTo) return;
    const live = snapshot();
    retainEdits(live, after);
    const { model, invalid } = draftValues(live);
    // Only a confirmed choice can replace a supplied name or ID, as part of the same undo.
    if (selected && !accept) {
      if (remote.name.trim() && model.name.trim() !== remote.name.trim()) model.name = "";
      if (model.official_id.trim() !== remote.official_id.trim()) model.official_id = "";
    }
    if (accept && [...invalid].some(key => accept.startsWith(key === "price_items" ? "price." : key))) {
      issues.value = [...new Set([...issues.value, "请先检查当前输入的格式，再采用官网值。"])]; return;
    }
    const result = mergePrefill(model, remote, automatic.value, new Set([...protectedGroups, ...invalid]), accept, !current.value, protectedPriceScopes);
    suggestions.value = accept ? suggestions.value.filter(item => item.key !== accept) : result.suggestions;
    if (result.changes.size) {
      const text = modelNotes(result.model);
      writing = true;
      try {
        for (const key of result.changes) {
          Object.assign(draft.value, { [key]: result.model[key] });
          filled.add(key);
        }
        for (const section of noteKeys) if (sections[section].some(key => result.changes.has(key))) notes.value[section] = text[section];
        if (result.changes.has("sources")) primary.value = result.model.sources[0]!.url;
      } finally { writing = false; }
      automatic.value = result.automatic;
      for (const key of result.written) written.value.add(key);
      canUndo.value = true;
    }
    after = snapshot();
    if (result.changes.has("price_items")) after.model.price_items = copyStandardModel(result.model).price_items;
    issues.value = [...new Set([...issues.value, ...result.issues.map(issue => "解析失败，已跳过" + standardFieldLabel(issue.path) + "：" + issue.message)])];
  }

  function undo() {
    if (!undoTo || !after) return;
    const live = snapshot();
    retainEdits(live, after);
    writing = true;
    try {
      for (const key of filled) {
        if (key === "price_items" && live.invalidUnits) continue;
        Object.assign(draft.value, { [key]: undoTo.model[key] });
      }
      for (const section of noteKeys) {
        if (sections[section].some(key => filled.has(key))) notes.value[section] = undoTo.notes[section];
      }
      if (filled.has("sources")) primary.value = undoTo.primary;
      automatic.value = undoTo.automatic;
    } finally { writing = false; }
    begin();
  }

  async function run(taskId?: string, choice?: PrefillChoice) {
    const data = prefillInput(choice ? { ...draft.value, company: choice.company, name: choice.name || "", official_id: choice.officialId } : draft.value, primary.value);
    if (running.value || (!taskId && !data)) return;
    begin();
    retryTask = taskId;
    selected = choice;
    const skippedUrl = data?.officialUrl && (!isOfficialURL(data.officialUrl) ||
      !/^https:\/\/(?:[a-z0-9-]+\.)+[a-z]{2,63}(?::443)?(?:\/[^?#\\\s]*)?$/i.test(data.officialUrl) ||
      new TextEncoder().encode(data.officialUrl).length > 1024);
    if (skippedUrl) {
      delete data.officialUrl;
      issues.value = ["本次跳过了填写的网址，改用已登记的官方来源。请核对原厂 HTTPS 链接，去掉查询参数和片段。"];
    }
    const urlIssues = issues.value;
    const { signal } = request = new AbortController();
    undoTo = snapshot(); after = snapshot();
    running.value = true;
    try {
      const read = (id: string) => apiRequest<PrefillTask>({ url: endpoint + "/" + encodeURIComponent(id), signal });
      let task = taskId ? await read(taskId) : await apiRequest<PrefillTask>({ url: endpoint, method: "POST", data, signal });
      const id = taskId ?? task.taskId, deadline = Date.now() + 5 * 60_000;
      let revision: number | undefined;
      while (!signal.aborted) {
        if (!id || task.taskId !== id) throw new Error("补全任务不一致，请重试。");
        const pending = task.status === "QUEUED" || task.status === "RUNNING";
        const stale = revision !== undefined && task.revision !== undefined && task.revision < revision;
        if (!stale) {
          if (task.issues) issues.value = [...new Set([...urlIssues, ...task.issues])];
          if (task.status === "AMBIGUOUS") {
            if (canUndo.value) undo();
            choices.value = (task.choices ?? []).filter(item => item.officialId?.trim() && item.company?.trim() &&
              (!data || item.company.trim().toLowerCase() === data.company.toLowerCase()));
            message.value = task.message || "请选择要补全的型号。";
            return;
          }
          if (!pending && task.status !== "SUCCEEDED") throw new Error(task.message || "暂未获取到官方资料。");
          if (task.model && (task.status === "SUCCEEDED" || (task.status === "RUNNING" && !taskId))) {
            const result = copyStandardModel(task.model);
            const exact = !!data && matchesPrefill(data, result, pending);
            if (!pending && (!result.company.trim() || !result.official_id.trim() || (!taskId && !exact))) {
              if (canUndo.value) undo();
              message.value = "未确认厂商和官方 ID，请核对型号。";
              return;
            }
            if (taskId) {
              // A DSH link has no employee-selected identity until its final model is loaded.
              const stored = task.existingModelId ? await standardModelsApi.get(task.existingModelId, signal) : undefined;
              if (signal.aborted) return;
              writing = true;
              try {
                if (stored) {
                  openExisting(stored);
                  if (!stored.permissions.can_edit) return;
                }
              } finally { writing = false; }
              undoTo = snapshot(); after = snapshot();
            }
            if ((exact || taskId) && (!pending || !remote || (task.revision === undefined ? !same(remote, result) : task.revision !== revision))) {
              revision = task.revision ?? revision;
              remote = result;
              links.value = [...new Set([...result.sources.map(item => item.url),
                ...[...result.capacity, ...result.api_access, ...result.abilities, ...result.lifecycle, ...result.price_items].map(item => item.source_url || "")].filter(isOfficialURL))];
              fill();
            }
          }
          if (!pending) {
            if (!task.model || !remote) throw new Error("暂未获取到官方资料。");
            if (task.existingModelId && task.existingModelId !== current.value?.id) existing.value = task.existingModelId;
            unavailable.value = prefillStats(remote, new Map()).missing;
            if (!remote.name.trim()) unavailable.value.unshift("官方标准名称");
            completed.value = true;
            return;
          }
        }
        if (stale && !pending) throw new Error("补全任务版本已过期，已保留最新草稿。");
        if (Date.now() > deadline) throw new Error("等待官网资料超时，请稍后重试。");
        await pause(signal);
        if (signal.aborted) return;
        task = await read(id);
      }
    } catch (error) {
      if (signal.aborted) return;
      const reason = error instanceof Error ? error.message : "";
      message.value = reason && reason.length <= 48 ? reason : "暂时无法补全，请稍后重试。";
    } finally { if (!signal.aborted) running.value = false; }
  }
  function choose(item: PrefillChoice) { return run(undefined, item); }
  function retry() { return run(retryTask, selected); }
  function adopt(item: PrefillSuggestion) { fill(item.key); }
  return { ready, running, message, completed, choices, links, stats, issues, unavailable, suggestions, existing, canUndo, run, undo, choose, retry, adopt, reset, cancel };
}
