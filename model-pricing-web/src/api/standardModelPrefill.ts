import Decimal from "decimal.js";
import { abilityLabels, copyStandardModel, fieldLabels, formatStandardPrice, inputModalityLabels, modelTypeLabels, validateStandardModel } from "./standardModels.contract.ts";
import { modelColumn } from "./standardModelFieldSchema.ts";
import { modelParameterLabel } from "./standardModelPresentation.ts";
import type { StandardModelData, StandardPrice } from "./standardModels.types.ts";

export interface PrefillIdentity { company: string; name?: string; officialId?: string; modelType?: string; officialUrl?: string }
export interface PrefillChoice extends PrefillIdentity { officialId: string }
export function prefillInput(model: StandardModelData, primary: string): PrefillIdentity | undefined {
  const company = model.company.trim(), name = model.name.trim(), officialId = model.official_id.trim();
  if (!company || !(name || officialId)) return;
  return { company, ...(name && { name }), ...(officialId && { officialId }),
    ...(model.model_type && { modelType: model.model_type }), ...(primary.trim() && { officialUrl: primary.trim() }) };
}

// Single-field searches only establish the other half of the identity at success.
export function matchesPrefill(input: PrefillIdentity, model: StandardModelData, pending: boolean) {
  if (!model.official_id.trim() || model.company.trim().toLowerCase() !== input.company.toLowerCase()) return false;
  if (input.officialId && model.official_id.trim() !== input.officialId) return false;
  return !pending || !!(input.officialId && input.name && input.name === model.name.trim());
}
export interface PrefillTask {
  taskId: string;
  status: "QUEUED" | "RUNNING" | "SUCCEEDED" | "FAILED" | "AMBIGUOUS";
  message?: string;
  revision?: number;
  issues?: string[];
  model?: StandardModelData;
  choices?: PrefillChoice[];
  existingModelId?: string;
}
export interface PrefillSuggestion { key: string; label: string; value: string; url?: string }
export type PrefillGroup = keyof StandardModelData;
export type AutomaticValues = Map<string, string>;

export function priceScope(price: StandardPrice) {
  return JSON.stringify([price.task_type, price.label.trim(), price.currency, price.unit_code, price.unit_quantity,
    price.condition, Object.entries(price.dimensions ?? {}).sort(([a], [b]) => a.localeCompare(b))]);
}

function blankTemplate(price: StandardPrice) {
  const label = price.item_key === "price_1" ? "输入" : price.item_key === "price_2" ? "输出" : "";
  return label && price.label === label && !price.amount && price.currency === "USD" && price.unit_code === "TOKEN"
    && price.unit_quantity === "1000000" && price.condition === "标准 API 计费" && !price.source_url
    && !Object.keys(price.dimensions).length;
}

/** Only populate missing fields or values still identical to the last automatic fill.
 * Re-evaluate against the live draft when the user explicitly accepts a suggestion. */
export function mergePrefill(
  live: StandardModelData, remote: StandardModelData, last: AutomaticValues,
  protectedGroups = new Set<PrefillGroup>(), accept?: string, newModel = false, protectedPriceScopes = new Set<string>(),
) {
  const model = copyStandardModel(live), source = copyStandardModel(remote);
  const automatic = new Map(last), changes = new Set<PrefillGroup>();
  const suggestions: PrefillSuggestion[] = [];
  // Capture time is not the date on which an employee verifies the draft.
  const issues = validateStandardModel({ ...source, checked_at: "" });
  const written = new Set<string>();
  function valid(path: string) {
    return !issues.some(issue => issue.path === path || issue.path.startsWith(path + "."));
  }
  function offer(group: PrefillGroup, key: string, current: unknown, proposed: unknown, label: string, value: string, url?: string) {
    const previous = last.get(key);
    if (accept ? accept !== key : protectedGroups.has(group) ||
        (group === "price_items" && protectedPriceScopes.has(key)) || (previous !== undefined
      ? JSON.stringify(current) !== previous : current !== undefined && current !== "")) {
      suggestions.push({ key, label, value, url });
      return false;
    }
    written.add(key);
    automatic.set(key, JSON.stringify(proposed));
    changes.add(group);
    return true;
  }
  if (source.company.trim() && source.official_id.trim()) {
    for (const key of ["company", "name", "official_id"] as const) {
      const value = source[key].trim();
      if (!value || !valid(key) || live[key].trim() === value) continue;
      if (key === "name" && live.name.trim()) {
        if (offer(key, key, live.name, value, "官方标准名称", value)) model.name = value;
      } else if (!accept && !live[key].trim() && !protectedGroups.has(key)) {
        model[key] = value;
        automatic.set(key, JSON.stringify(value));
        changes.add(key);
        written.add(key);
      }
    }
  }
  if (source.model_type && valid("model_type") && source.model_type !== live.model_type &&
      offer("model_type", "model_type", live.model_type, source.model_type, "模型类型", modelTypeLabels[source.model_type]!)) {
    model.model_type = source.model_type;
  }
  for (const group of ["input_modalities", "output_modalities"] as const) {
    const incoming = source[group];
    if (!incoming.length || !valid(group) || JSON.stringify([...incoming].sort()) === JSON.stringify([...live[group]].sort())) continue;
    if (offer(group, group, live[group].length ? live[group] : undefined, incoming, fieldLabels[group]!, incoming.map(x => inputModalityLabels[x]).join("、"))) {
      model[group] = incoming;
    }
  }
  for (const group of ["capacity", "api_access", "lifecycle", "abilities"] as const) {
    const rows: (StandardModelData["abilities"][number] | StandardModelData["capacity"][number])[] = model[group];
    for (const [i, row] of source[group].entries()) {
      if (!valid(group + "[" + i + "]")) continue;
      const canonical = modelColumn(row.key, group)?.path ?? row.key;
      const index = rows.findIndex(r => (modelColumn(r.key, group)?.path ?? r.key) === canonical);
      const current = rows[index];
      if (current) row.key = current.key;
      const comparable = (r: typeof row) => "state" in r ? [r.state, r.description] : [r.disclosure, r.value, r.unit, r.condition, r.scope, r.semantics];
      if (current && JSON.stringify(comparable(current)) === JSON.stringify(comparable(row))) continue;
      const text = "state" in row ? [abilityLabels[row.state], row.description] : [row.value || row.disclosure, row.unit, row.condition, row.scope];
      if (!offer(group, group + "." + row.key, current, row, modelParameterLabel(row.key), text.filter(Boolean).join(" · "), row.source_url)) continue;
      if (index < 0) rows.push(row);
      else rows[index] = row;
    }
  }
  const scopes = new Set<string>();
  for (const [i, price] of source.price_items.entries()) {
    if (!valid("price_items[" + i + "]")) continue;
    const scope = priceScope(price);
    if (scopes.has(scope)) continue;
    scopes.add(scope);
    const current = model.price_items.find(row => priceScope(row) === scope);
    if (current?.amount && /^\d+(\.\d+)?$/.test(current.amount) && new Decimal(current.amount).eq(price.amount)) continue;
    const next = current ? { ...current, amount: price.amount, source_url: price.source_url || current.source_url } : price;
    if (!current) {
      let n = 1;
      while (model.price_items.some(row => row.item_key === next.item_key)) next.item_key = "prefill_" + n++;
    }
    if (!offer("price_items", "price." + scope, current?.amount ? current : undefined, next, price.label,
      formatStandardPrice(price) + " · " + price.condition, price.source_url)) continue;
    if (current) Object.assign(current, next);
    else model.price_items.push(next);
  }
  if (newModel && changes.has("price_items")) model.price_items = model.price_items.filter(price => !blankTemplate(price) || protectedPriceScopes.has("price." + priceScope(price)));
  for (const [i, item] of source.sources.entries()) {
    if (!valid("sources[" + i + "]") || model.sources.some(row => row.url === item.url)) continue;
    if (offer("sources", "source." + item.url, undefined, item, item.label, item.url, item.url)) model.sources.push(item);
  }
  return { model, automatic, suggestions, changes, written, count: written.size, invalid: issues.length, issues };
}

/** Count the current, saveable draft. Empty seeded price rows and discarded candidates never count. */
export function prefillStats(model: StandardModelData, automatic: AutomaticValues, written = new Set<string>()) {
  const groups = new Set<PrefillGroup>(), present = new Set<PrefillGroup>();
  const categories = new Set<string>();
  const undisclosed: string[] = [];
  let prices = 0, manual = 0, filledPrices = 0;
  const issues = validateStandardModel(model);
  const invalid = (path: string) => issues.some(item => item.path === path || item.path.startsWith(path + "."));
  function count(group: PrefillGroup, key: string, value: unknown) {
    present.add(group);
    if (automatic.get(key) !== JSON.stringify(value)) { manual++; return; }
    groups.add(group);
    if (!written.has(key)) return;
    if (group === "price_items") filledPrices++;
    else if (["company", "name", "official_id", "model_type"].includes(group)) categories.add("identity");
    else if (group.endsWith("_modalities")) categories.add("modalities");
    else categories.add(group);
  }
  for (const key of ["company", "name", "official_id"] as const) {
    if (model[key].trim() && automatic.has(key)) count(key, key, model[key]);
  }
  for (const group of ["model_type", "input_modalities", "output_modalities"] as const) {
    if (model[group].length && !invalid(group)) count(group, group, model[group]);
  }
  for (const group of ["capacity", "abilities", "api_access", "lifecycle"] as const) {
    model[group].forEach((row, index) => {
      if (invalid(group + "[" + index + "]")) return;
      const key = group + "." + row.key;
      count(group, key, row);
      if (("state" in row ? row.state : row.disclosure) === "UNDISCLOSED" && automatic.get(key) === JSON.stringify(row))
        undisclosed.push(modelColumn(row.key, group)?.label ?? modelParameterLabel(row.key));
    });
  }
  model.price_items.forEach((row, index) => {
    if (invalid("price_items[" + index + "]")) return;
    prices++;
    count("price_items", "price." + priceScope(row), row);
  });
  model.sources.forEach((row, index) => {
    if (!invalid("sources[" + index + "]")) count("sources", "source." + row.url, row);
  });
  const all = ["model_type", "input_modalities", "output_modalities", "capacity", "abilities", "api_access", "lifecycle", "price_items", "sources"] as const;
  const missing = all.filter(group => !present.has(group)).map(group => fieldLabels[group]);
  return { groups, prices, manual, missing, undisclosed, filledGroups: categories.size, filledPrices };
}
