<script setup lang="ts">
import { computed, h, onBeforeUnmount, onMounted, reactive, ref, watch } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { CopyDocument } from "@element-plus/icons-vue";
import { resourceAccessLinesApi, type AccessLine, type AccessLineCopyField, type AccessLineInput, type AccessLineTest, type AccessLineTestCategory, type DeletedAccessLine } from "../../../api/resourceAccessLines";
import { resourceOperationsApi } from "../../../api/resourceOperations";
import { canAdmitResource, canBindFormalConfig } from "../../../api/resourceOperations.contract";
import type { ResourceWorkflowActions } from "../../../api/resourceWorkflow.contract";
import { resourcesApi } from "../../../api/resources";
import type { ResourceRow } from "../../../api/resources.types";
import { resourceRegionLabels } from "../../../api/resources.contract";
import type { SupplierTestProtocolDTO, SupplierTestProtocolOptionDTO } from "../../../api/supplierTestConfigGroups";
import InterfaceProtocolPicker from "../../../components/InterfaceProtocolPicker.vue";
import ResourceOperationsPanel from "../resources/ResourceOperationsPanel.vue";
import { formatDateTime } from "../../../domain/date";
import { copyText } from "../../../utils/clipboard";

const props = defineProps<{ resource: ResourceRow; accessState: string }>();
const emit = defineEmits<{ close: []; updated: [admission: boolean]; showReports: [] }>();
const lines = ref<AccessLine[]>([]);
const deletedLines = ref<DeletedAccessLine[]>([]);
const loading = ref(false), listError = ref(""), unavailable = ref(""), canAdd = ref(false);
const canManage = ref(false), canTest = ref(false), rowBusy = ref(""), copying = ref("");
const canSetSupply = ref(false);
const workflow = ref<ResourceWorkflowActions>(), workflowError = ref("");
const admissionState = ref<"" | "ADMITTED" | "PENDING_BUSINESS">("");
const submittedLine = ref<Pick<AccessLine, "id" | "name">>();
const pendingBusiness = computed(() => [props.accessState, admissionState.value].includes("PENDING_BUSINESS") && !props.resource.ever_admitted);
const pendingLine = computed(() => pendingBusiness.value ? workflow.value?.prepared_access_line ?? submittedLine.value : undefined);
const pendingBusinessMessage = computed(() => {
  const lineName = pendingLine.value?.name;
  return lineName
    ? `「${lineName}」已提交接入登记，商务办理完成后自动接入。`
    : "本资源已有线路提交接入登记，商务办理完成后自动接入。";
});
const canRegister = computed(() => canManage.value && workflow.value?.can_admit && firstAccessAvailable());
const supplyingCount = computed(() => lines.value.filter(line => line.formal_registered).length);
const editing = ref(false), saving = ref(false), starting = ref(false), testError = ref(""), saveError = ref("");
const editedLine = ref<AccessLine>();
const newLineEditorHost = ref<HTMLElement>();
const rowEditorHost = ref<HTMLElement>();
const editorHost = computed(() => editedLine.value ? rowEditorHost.value : newLineEditorHost.value);
const expandedLineIDs = computed(() => editedLine.value ? [editedLine.value.id] : []);
const protocolOptions = ref<SupplierTestProtocolOptionDTO[]>([]), protocolError = ref(""), protocolLoading = ref(false);
const protocolDialog = ref(false), protocolStale = ref(false);
const protocols = ref<SupplierTestProtocolDTO[]>([]);
const protocolDrafts = ref<Record<string, string>>({});
const form = reactive({ name: "", model: "", base: "", key: "" });
const test = ref<AccessLineTest>();
const job = ref("");
let readRequest: AbortController | undefined, protocolRequest: AbortController | undefined, testRequest: AbortController | undefined;
let workflowRequest: AbortController | undefined;
const admitLifecycle = ref(crypto.randomUUID());
let pollTimer: ReturnType<typeof setTimeout> | undefined;
let linePollTimer: ReturnType<typeof setTimeout> | undefined;
let active = true;

const payload = computed<AccessLineInput>(() => ({
  name: form.name.trim(), supplier_model_id: form.model.trim(), base_url: form.base.trim(), api_key: form.key.trim(),
  protocols: protocols.value,
}));
const target = computed(() => JSON.stringify({ ...payload.value, name: "" }));
const renameOnly = computed(() => Boolean(editedLine.value?.configuration_locked));
const connectionChanged = computed(() => {
  const line = editedLine.value;
  return line && !renameOnly.value && (Boolean(payload.value.api_key)
    || payload.value.supplier_model_id !== line.supplier_model_id || payload.value.base_url !== line.base_url
    || protocolSignature(payload.value.protocols) !== protocolSignature(line.protocols ?? []));
});
const valid = computed(() => Boolean(payload.value.name && (renameOnly.value || (payload.value.supplier_model_id
  && payload.value.base_url && (editedLine.value || payload.value.api_key)))));
const pending = computed(() => Boolean(job.value && (!test.value || ["QUEUED", "RUNNING", "SCHEDULED"].includes(test.value.status))));
const complete = computed(() => test.value?.status === "SUCCEEDED" && typeof test.value.connection_passed === "boolean");
const canSave = computed(() => valid.value && !starting.value && (Boolean(editedLine.value) || complete.value));

function protocolSignature(items: SupplierTestProtocolDTO[]) {
  return JSON.stringify(items.map(item => [item.id, item.path ?? ""]).sort(([a], [b]) => (a ?? "").localeCompare(b ?? "")));
}

function message(value: unknown, fallback: string) {
  return value instanceof Error ? value.message : fallback;
}

function firstAccessAvailable() {
  return canBindFormalConfig(props.resource) && props.accessState !== "CANCELED" && admissionState.value !== "ADMITTED";
}

async function loadWorkflow() {
  workflowRequest?.abort();
  const request = workflowRequest = new AbortController();
  workflowError.value = "";
  try {
    const result = await resourceOperationsApi.workflow(props.resource.id, request.signal);
    if (!request.signal.aborted) workflow.value = result;
  } catch (error) {
    if (request.signal.aborted) return;
    workflow.value = undefined;
    workflowError.value = message(error, "办理信息加载失败，请重试。");
  }
}

async function registerAccess(selectedLine: AccessLine) {
  if (!canRegister.value || rowBusy.value || editing.value || pendingLine.value?.id === selectedLine.id) return;
  rowBusy.value = selectedLine.id;
  try {
    const { id, region } = props.resource;
    const [resource, actions, currentLines] = await Promise.all([
      resourcesApi.get(id, region), resourceOperationsApi.workflow(id), resourceAccessLinesApi.list(id),
    ]);
    if (!active || !firstAccessAvailable()) return;
    const line = currentLines.list.find(item => item.id === selectedLine.id);
    if (currentLines.resource_id !== id || !line || line.revision !== selectedLine.revision || line.test_running) {
      throw new Error("线路或测试状态已变化，请核对当前线路后重试。");
    }
    if (!line.key_set || !line.internal_connectivity_passed) {
      throw new Error("请先设置 API Key 并通过这条线路的内部连通性测试。");
    }
    const prepared = actions.prepared_access_line;
    const previousLine = pendingBusiness.value ? prepared ?? submittedLine.value : undefined;
    if (previousLine?.id === line.id) return;
    const alreadyBound = canAdmitResource(resource) && prepared?.id === line.id && prepared.internal_connectivity_passed;
    if (!currentLines.can_manage || !actions.can_admit || !canBindFormalConfig(resource) || (!alreadyBound && !actions.can_bind)) {
      throw new Error("当前资源无法登记接入，请刷新后重试。");
    }
    const fields = [
      ["供应商", resource.supplier_name], ["标准模型", resource.model_name], ["资源 ID", `#${resource.id}`],
      ["接入线路", line.name], ["接口模型 ID", line.supplier_model_id],
      ["平台", resourceRegionLabels[resource.region] || resource.region],
      ["采购系数", resource.coefficient.replace(/(\.\d*?)0+$/, "$1").replace(/\.$/, "")],
      ["生产 Base URL", line.base_url], ["API Key", "已设置（脱敏）"],
      ...(line.protocols?.length ? [["接口协议", line.protocols.map(item => item.path ? `${item.id} ${item.path}` : item.id).join("，")]] : []),
      ["内部连通性测试", "已通过"],
    ];
    let confirmed = false;
    const confirmation = h("div", [
      h("dl", { class: "supply-line-confirmation" }, fields.flatMap(([label, value]) => [h("dt", label), h("dd", value || "—")])),
      pendingBusiness.value
        ? h("p", { class: "supply-line-risk" }, previousLine
          ? `确认后将用「${line.name}」替换「${previousLine.name}」作为首次接入线路。`
          : `确认后将用「${line.name}」替换当前待商务办理的线路。`)
        : null,
      line.has_stress_report ? null : h("p", { class: "supply-line-risk" }, "这条线路的当前配置暂无压测记录。"),
      h("label", { class: "supply-line-confirm-check" }, [
        h("input", { type: "checkbox", onChange: (event: Event) => { confirmed = (event.target as HTMLInputElement).checked; } }),
        "我已核对线路信息，并在生产平台完成配置",
      ]),
    ]);
    try {
      await ElMessageBox.confirm(confirmation, "登记接入", {
        confirmButtonText: "确认登记", cancelButtonText: "取消", type: "warning",
        beforeClose(action, _instance, done) {
          if (action === "confirm" && !confirmed) {
            ElMessage.warning("请勾选确认已在生产平台完成配置。");
            return;
          }
          done();
        },
      });
    } catch { return; }
    if (!active || !firstAccessAvailable()) return;

    const completionNote = `已核对 ${resource.model_name} 的生产配置`;
    const group = alreadyBound ? undefined : await resourceOperationsApi.configGroup(id).catch(() => undefined);
    if (!active || !firstAccessAvailable()) return;
    const result = alreadyBound
      ? await resourceOperationsApi.admit(resource, {
        reason: `登记 ${resource.model_name} 接入`, externalConfirmed: true, completionNote,
      }, admitLifecycle.value)
      : await resourceOperationsApi.registerAccessLine(resource, line, group?.config_group_id, completionNote, admitLifecycle.value);
    if (!active) return;
    admitLifecycle.value = crypto.randomUUID();
    submittedLine.value = line;
    admissionState.value = result.state;
    ElMessage.success(result.state === "PENDING_BUSINESS" ? "已确认生产配置，商务办理完成后自动接入。" : "已登记接入");
    emit("updated", true);
  } catch (error) {
    if (active) ElMessage.error(message(error, "登记接入失败，请重试。"));
  } finally {
    if (active) {
      await Promise.all([loadWorkflow(), loadLines()]);
      rowBusy.value = "";
    }
  }
}

async function loadLines(silent = false) {
  clearTimeout(linePollTimer);
  readRequest?.abort();
  const request = readRequest = new AbortController();
  if (!silent) {
    loading.value = true;
    listError.value = "";
  }
  try {
    const result = await resourceAccessLinesApi.list(props.resource.id, request.signal);
    if (request.signal.aborted) return;
    if (result.resource_id !== props.resource.id) throw new Error("接入信息与当前资源不匹配，请重新打开。");
    lines.value = result.list;
    deletedLines.value = result.deleted ?? [];
    canAdd.value = result.can_add;
    canManage.value = result.can_manage;
    canTest.value = result.can_test;
    canSetSupply.value = result.can_set_supply;
    unavailable.value = result.unavailable_reason || "";
    if (lines.value.some(line => line.test_running)) {
      linePollTimer = setTimeout(() => void loadLines(true), 1800);
    }
  } catch (value) {
    if (!request.signal.aborted && !silent) listError.value = message(value, "接入信息加载失败，请重试");
  } finally {
    if (!request.signal.aborted) loading.value = false;
  }
}

async function loadProtocols() {
  protocolRequest?.abort();
  const request = protocolRequest = new AbortController();
  protocolLoading.value = true;
  protocolError.value = "";
  try {
    const response = await resourceAccessLinesApi.protocols(request.signal);
    if (!request.signal.aborted) {
      protocolOptions.value = response.items;
      protocolStale.value = response.stale;
    }
  } catch (value) {
    if (!request.signal.aborted) protocolError.value = message(value, "协议目录加载失败");
  } finally {
    if (!request.signal.aborted) protocolLoading.value = false;
  }
}

function invalidateTest() {
  clearTimeout(pollTimer);
  testRequest?.abort();
  job.value = "";
  test.value = undefined;
  testError.value = "";
  saveError.value = "";
}

watch(target, invalidateTest, { flush: "sync" });

function closeEditor() {
  invalidateTest();
  form.key = "";
  editedLine.value = undefined;
  editing.value = false;
}

function openEditor(line?: AccessLine) {
  editedLine.value = line;
  Object.assign(form, { name: line?.name ?? "", model: line?.supplier_model_id ?? "", base: line?.base_url ?? "", key: "" });
  protocols.value = line?.protocols ?? [];
  editing.value = true;
}

function openProtocolDialog() {
  protocolDrafts.value = Object.fromEntries(protocols.value.map(item => [item.id, item.path || ""]));
  protocolDialog.value = true;
  if (!protocolOptions.value.length) void loadProtocols();
}

function confirmProtocols() {
  protocols.value = Object.entries(protocolDrafts.value)
    .sort(([left], [right]) => left.localeCompare(right))
    .map(([id, path]) => path ? { id, path } : { id });
  protocolDialog.value = false;
}

async function pollTest() {
  clearTimeout(pollTimer);
  testRequest?.abort();
  const request = testRequest = new AbortController();
  const jobID = job.value;
  testError.value = "";
  try {
    const status = await resourceAccessLinesApi.testStatus(props.resource.id, jobID, request.signal);
    if (request.signal.aborted) return;
    if (status.job_id !== jobID) throw new Error("测试结果与当前任务不匹配，请重试。");
    test.value = status;
    if (pending.value) pollTimer = setTimeout(() => void pollTest(), 1800);
  } catch (value) {
    if (!request.signal.aborted) testError.value = message(value, "读取测试结果失败");
  }
}

async function startTest() {
  if (!valid.value || starting.value || pending.value || saving.value) return;
  invalidateTest();
  starting.value = true;
  const submittedTarget = target.value;
  try {
    const receipt = await resourceAccessLinesApi.startTest(props.resource.id, payload.value);
    if (!active || !editing.value || target.value !== submittedTarget) return;
    job.value = receipt.job_id;
    void pollTest();
  } catch (value) {
    if (active) testError.value = message(value, "发起连通性测试失败");
  } finally {
    starting.value = false;
  }
}

async function save() {
  if (!canSave.value || saving.value) return;
  saving.value = true;
  saveError.value = "";
  const testJobID = job.value;
  const line = editedLine.value;
  try {
    if (line) {
      const { name, ...connection } = payload.value;
      await resourceAccessLinesApi.update(props.resource.id, line.id, {
        name, expected_revision: line.revision, ...(connectionChanged.value ? { connection } : {}),
      });
    } else {
      await resourceAccessLinesApi.save(props.resource.id, { ...payload.value, test_job_id: testJobID }, testJobID);
    }
    if (!active) return;
    closeEditor();
    ElMessage.success("接入信息已保存");
    await Promise.all([loadWorkflow(), loadLines()]);
  } catch (value) {
    if (active) saveError.value = message(value, "保存接入信息失败");
  } finally {
    saving.value = false;
  }
}

async function removeLine(line: AccessLine) {
  try {
    await ElMessageBox.confirm(`删除「${line.name}」？历史测试报告和操作记录仍可查看。`, "删除接入信息", {
      type: "warning", confirmButtonText: "确认删除", cancelButtonText: "取消",
    });
  } catch {
    return;
  }
  if (!active) return;
  rowBusy.value = line.id;
  try {
    await resourceAccessLinesApi.remove(props.resource.id, line.id, line.revision);
    if (!active) return;
    ElMessage.success("接入信息已删除");
    await Promise.all([loadWorkflow(), loadLines()]);
  } catch (value) {
    if (active) ElMessage.error(message(value, "删除接入信息失败"));
  } finally {
    rowBusy.value = "";
  }
}

async function changeLineSupply(line: AccessLine) {
  const enable = !line.formal_registered;
  if (!canSetSupply.value || rowBusy.value || editing.value ||
      (enable ? !line.key_set || line.base_url === "demo" : supplyingCount.value <= 1)) return;
  const action = enable ? "设为正式供货" : "停用正式供货";
  const risk = enable && line.latest_internal_connectivity !== true;
  const platform = resourceRegionLabels[props.resource.region] || props.resource.region;
  let confirmed = false;
  rowBusy.value = line.id;
  try {
    const details = [["线路", line.name], ["平台", platform], ["供货模型 ID", line.supplier_model_id], ["接口地址", line.base_url]];
    const confirmation = h("div", [
      h("dl", { class: "supply-line-confirmation" }, details.flatMap(([label, value]) => [h("dt", label), h("dd", value)])),
      risk ? h("p", { class: "supply-line-risk" }, line.latest_internal_connectivity === false
        ? "当前线路的内部连通性测试未通过，启用后可能影响供货。"
        : "当前线路没有有效的内部连通性测试结果，启用后可能影响供货。") : null,
      h("label", { class: "supply-line-confirm-check" }, [
        h("input", { type: "checkbox", onChange: (event: Event) => {
          confirmed = (event.target as HTMLInputElement).checked;
        } }),
        enable ? "我已在生产平台完成配置" : "我已在生产平台停用这条线路",
      ]),
    ]);
    try {
      await ElMessageBox.confirm(confirmation, action, {
        confirmButtonText: "确认", cancelButtonText: "取消",
        beforeClose(selected, _instance, done) {
          if (selected === "confirm" && !confirmed) {
            ElMessage.warning("请勾选确认已在生产平台完成操作。");
            return;
          }
          done();
        },
      });
    } catch { return; }
    if (!active) return;
    await resourceAccessLinesApi.setSupply(props.resource.id, line, enable, risk);
    if (!active) return;
    ElMessage.success(enable ? "已登记正式供货" : "已停用正式供货");
    await loadLines();
  } catch (value) {
    if (active) {
      ElMessage.error(message(value, `${action}失败`));
      await loadLines();
    }
  } finally {
    rowBusy.value = "";
  }
}

async function retestLine(line: AccessLine, category: AccessLineTestCategory) {
  const label = category === "stress" ? "压力测试" : "连通性测试";
  rowBusy.value = line.id;
  try {
    await resourceAccessLinesApi.retest(props.resource.id, line, category);
    if (!active) return;
    ElMessage.success(`${label}已发起`);
    await loadLines();
  } catch (value) {
    if (active) ElMessage.error(message(value, `发起${label}失败`));
  } finally {
    rowBusy.value = "";
  }
}

async function copyLineField(line: AccessLine, field: AccessLineCopyField) {
  if (copying.value) return;
  copying.value = `${line.id}:${field}`;
  try {
    const { value } = await resourceAccessLinesApi.copyField(props.resource.id, line, field);
    if (!active) return;
    await copyText(value);
    if (active) ElMessage.success("已复制");
  } catch (error) {
    if (active) ElMessage.error(message(error, "复制失败，请重试"));
  } finally {
    copying.value = "";
  }
}

onMounted(() => { void loadLines(); void loadWorkflow(); });
onBeforeUnmount(() => {
  active = false;
  readRequest?.abort();
  protocolRequest?.abort();
  workflowRequest?.abort();
  clearTimeout(linePollTimer);
  invalidateTest();
  form.key = "";
});
</script>

<template>
  <el-dialog :model-value="true" :title="`接入信息 · ${resource.model_name}`"
    width="min(1080px, 96vw)" top="6vh" append-to-body :close-on-click-modal="false"
    :show-close="!saving && !starting && !rowBusy" :close-on-press-escape="!saving && !starting && !rowBusy"
    @update:model-value="(visible: boolean) => { if (!visible) emit('close') }">
    <p class="resource-context">{{ resource.supplier_name }} · {{ resource.resource_type || "资源类型未填写" }} · 资源 #{{ resource.id }}</p>
    <div v-loading="loading" class="access-lines">
      <el-alert v-if="listError" type="error" :closable="false" :title="listError">
        <el-button link type="primary" @click="loadLines">重试</el-button>
      </el-alert>
      <template v-else>
        <el-alert v-if="unavailable" type="warning" :closable="false" :title="unavailable" />
        <el-alert v-if="pendingBusiness" type="info" :closable="false" :title="pendingBusinessMessage"
          description="新增接入信息只保存线路。" />
        <el-alert v-if="workflowError" type="warning" :closable="false" :title="workflowError">
          <el-button link type="primary" @click="loadWorkflow">重试</el-button>
        </el-alert>
        <div v-if="canAdd && !editing" class="actions">
          <el-button type="primary" :disabled="Boolean(rowBusy)" @click="openEditor()">新增接入信息</el-button>
        </div>
        <div v-if="editing && !editedLine" ref="newLineEditorHost" />
        <Teleport v-if="editing && editorHost" :to="editorHost">
        <el-form class="line-editor" label-position="top" :disabled="starting || saving" @submit.prevent="save">
          <div class="form-grid">
            <el-form-item label="接入信息名称" required>
              <el-input v-model="form.name" maxlength="128" placeholder="例如 华东备用线路" />
            </el-form-item>
            <el-form-item v-if="!renameOnly" label="供货模型 ID" required>
              <el-input v-model="form.model" maxlength="128" />
            </el-form-item>
            <el-form-item v-if="!renameOnly" label="接口地址" required>
              <el-input v-model="form.base" maxlength="512" placeholder="https://api.example.com" />
            </el-form-item>
            <el-form-item v-if="!renameOnly" label="API Key" :required="!editedLine">
              <el-input v-model="form.key" type="password" maxlength="4096" autocomplete="new-password"
                :placeholder="editedLine ? '留空保留现有 Key' : ''" />
            </el-form-item>
          </div>
          <el-form-item v-if="!renameOnly" label="接口协议">
            <div class="protocol-summary">
              <el-button size="small" @click="openProtocolDialog">选择协议</el-button>
              <el-tag v-for="item in protocols" :key="item.id" size="small" effect="plain">
                {{ item.id }}<template v-if="item.path"> · {{ item.path }}</template>
              </el-tag>
              <el-tag v-if="!protocols.length" size="small" type="info">使用默认探测</el-tag>
            </div>
          </el-form-item>
          <p v-if="editedLine && connectionChanged" class="resource-context">连接配置变更后需要重新测试，当前测试结果会保留在历史报告中。</p>
          <el-alert v-else-if="testError" type="error" :closable="false" :title="testError">
            <el-button v-if="pending" link type="primary" @click="pollTest">重新读取结果</el-button>
          </el-alert>
          <el-alert v-else-if="pending" type="info" :closable="false" title="连通性测试进行中" />
          <el-alert v-else-if="complete" :type="test?.connection_passed ? 'success' : 'warning'" :closable="false"
            :title="test?.connection_passed ? '连通性测试通过' : '连通性测试未通过，仍可保存线路'" />
          <el-alert v-else-if="test" type="warning" :closable="false" title="未获得测试结果，请重新测试" />
          <p v-else-if="!editedLine" class="resource-context">当前配置完成一次连通性测试后即可保存。</p>
          <el-alert v-if="saveError" type="error" :closable="false" :title="saveError" />
          <div class="actions">
            <el-button @click="closeEditor">取消</el-button>
            <el-button v-if="!editedLine" :disabled="!valid || pending || saving" :loading="starting" @click="startTest">连通性测试</el-button>
            <el-button type="primary" native-type="submit" :disabled="!canSave" :loading="saving">保存</el-button>
          </div>
        </el-form>
        </Teleport>
        <el-table v-if="lines.length" :data="lines" row-key="id" :expand-row-keys="expandedLineIDs">
          <el-table-column label="接入信息名称" prop="name" min-width="134" />
          <el-table-column label="供货模型 ID" min-width="134">
            <template #default="{ row }">
              <div class="line-copy">
                <el-tooltip :content="row.supplier_model_id"><span>{{ row.supplier_model_id }}</span></el-tooltip>
                <el-tooltip v-if="canManage" content="复制供货模型 ID" :show-after="300">
                  <el-button link class="line-copy-button" :icon="CopyDocument" :disabled="Boolean(copying)"
                    aria-label="复制供货模型 ID" @click="copyLineField(row, 'supplier_model_id')" />
                </el-tooltip>
              </div>
            </template>
          </el-table-column>
          <el-table-column label="接口地址" min-width="160">
            <template #default="{ row }">
              <div class="line-copy">
                <el-tooltip :content="row.base_url"><span>{{ row.base_url }}</span></el-tooltip>
                <el-tooltip v-if="canManage" content="复制接口地址" :show-after="300">
                  <el-button link class="line-copy-button" :icon="CopyDocument" :disabled="Boolean(copying)"
                    aria-label="复制接口地址" @click="copyLineField(row, 'base_url')" />
                </el-tooltip>
              </div>
            </template>
          </el-table-column>
          <el-table-column label="API Key" width="112">
            <template #default="{ row }">
              <div class="line-copy">
                <span>{{ row.key_set ? "••••••••" : "未设置" }}</span>
                <el-tooltip v-if="row.can_copy_key" content="复制 API Key" :show-after="300">
                  <el-button link class="line-copy-button" :icon="CopyDocument" :disabled="Boolean(copying)"
                    aria-label="复制 API Key" @click="copyLineField(row, 'api_key')" />
                </el-tooltip>
              </div>
            </template>
          </el-table-column>
          <el-table-column label="连通结果" width="94">
            <template #default="{ row }">
              <el-tag v-if="row.test_running" type="primary" size="small">测试中</el-tag>
              <el-tag v-else-if="row.connection_passed === true" type="success" size="small">通过</el-tag>
              <el-tag v-else-if="row.connection_passed === false" type="danger" size="small">未通过</el-tag>
              <el-tag v-else type="info" size="small">待测试</el-tag>
            </template>
          </el-table-column>
          <el-table-column label="线路状态" width="100">
            <template #default="{ row }">
              <el-tag v-if="row.formal_registered" type="success" size="small">已登记供货</el-tag>
              <el-tag v-else type="info" size="small">未登记供货</el-tag>
            </template>
          </el-table-column>
          <!-- The Edit button opens the editor using the table's expanded row. -->
          <el-table-column type="expand" width="1" class-name="editor-expand-cell">
            <template #default="{ row }">
              <div v-if="editedLine?.id === row.id" ref="rowEditorHost" class="line-details" />
            </template>
          </el-table-column>
          <el-table-column v-if="canTest" label="测试" width="184" fixed="right">
            <template #default="{ row }">
              <div v-if="row.key_set" class="line-actions">
                <el-button size="small" class="line-action-neutral"
                  :disabled="editing || Boolean(rowBusy) || row.test_running" @click="retestLine(row, 'connectivity')">连通性测试</el-button>
                <el-button size="small" class="line-action-neutral"
                  :disabled="editing || Boolean(rowBusy) || row.test_running" @click="retestLine(row, 'stress')">压力测试</el-button>
              </div>
            </template>
          </el-table-column>
          <el-table-column v-if="canManage" label="操作" :width="canSetSupply ? 224 : 200" fixed="right">
            <template #default="{ row }">
              <div class="line-actions">
                <el-button size="small" class="line-action-neutral"
                  :disabled="editing || Boolean(rowBusy) || row.test_running"
                  :aria-expanded="editedLine?.id === row.id" @click="openEditor(row)">
                  {{ row.configuration_locked ? "改名" : "编辑" }}
                </el-button>
                <el-tooltip v-if="canSetSupply && row.formal_registered" content="已接入资源至少保留一条供货线路，请先启用另一条线路"
                  :disabled="supplyingCount > 1">
                  <span><el-button size="small" class="line-action-neutral"
                    :disabled="editing || Boolean(rowBusy) || supplyingCount <= 1" @click="changeLineSupply(row)">停用正式供货</el-button></span>
                </el-tooltip>
                <el-button v-else-if="canSetSupply" size="small" class="line-action-neutral"
                  :disabled="editing || Boolean(rowBusy) || !row.key_set || row.base_url === 'demo'" @click="changeLineSupply(row)">设为正式供货</el-button>
                <el-tooltip v-else-if="canRegister && pendingLine?.id !== row.id"
                  content="请先通过这条线路的内部连通性测试并设置 API Key" :disabled="row.internal_connectivity_passed && row.key_set">
                  <span><el-button size="small" class="line-action-neutral"
                    :disabled="editing || Boolean(rowBusy) || row.test_running || !row.internal_connectivity_passed || !row.key_set"
                    @click="registerAccess(row)">登记接入</el-button></span>
                </el-tooltip>
                <el-button v-if="!row.configuration_locked" size="small" type="danger" plain
                  :disabled="editing || Boolean(rowBusy) || row.test_running" @click="removeLine(row)">删除</el-button>
              </div>
            </template>
          </el-table-column>
        </el-table>
        <el-empty v-else-if="!loading && !editing" description="暂无可核实的接入信息" :image-size="60" />
        <el-collapse v-if="deletedLines.length">
          <el-collapse-item title="已删除的接入信息">
            <el-table :data="deletedLines" row-key="id">
              <el-table-column label="接入信息名称" prop="name" />
              <el-table-column label="删除时间">
                <template #default="{ row }">{{ formatDateTime(row.deleted_at) }}</template>
              </el-table-column>
              <el-table-column label="操作" width="112">
                <template #default><el-button link type="primary" @click="emit('showReports')">测试报告</el-button></template>
              </el-table-column>
            </el-table>
          </el-collapse-item>
        </el-collapse>
      </template>
    </div>
    <ResourceOperationsPanel v-if="workflow?.approved_prices.length" :resource="resource" variant="plain" approved-price-only
      @updated="emit('updated', false); loadWorkflow()" />
    <template #footer><el-button :disabled="saving || starting || Boolean(rowBusy)" @click="emit('close')">关闭</el-button></template>
  </el-dialog>
  <el-dialog v-model="protocolDialog" title="选择协议" width="min(680px, 94vw)" top="6vh" append-to-body
    :close-on-click-modal="false">
    <div class="protocol-picker-scroll">
      <InterfaceProtocolPicker v-model="protocolDrafts" :catalog="protocolOptions" :loading="protocolLoading"
        :load-error="protocolError" :stale="protocolStale" default-hint="未选择协议时，使用测试平台默认探测。">
        <template #retry><el-button link type="primary" @click="loadProtocols">重新加载协议</el-button></template>
      </InterfaceProtocolPicker>
    </div>
    <template #footer>
      <el-button @click="protocolDialog = false">取消</el-button>
      <el-button type="primary" :disabled="protocolLoading || Boolean(protocolError)" @click="confirmProtocols">确定</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.resource-context { color: var(--el-text-color-secondary); margin: 0 0 12px; }
.access-lines { display: grid; gap: 12px; min-width: 0; min-height: 110px; container-type: inline-size; }
.actions { display: flex; justify-content: flex-end; margin-top: 12px; }
.line-editor { padding: 16px; border: 1px solid var(--el-border-color-light); border-radius: 6px; }
.form-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 14px 16px; margin-bottom: 16px; }
.form-grid > :deep(.el-form-item) { min-width: 0; margin-bottom: 0; }
.line-editor .actions { flex-wrap: wrap; gap: 8px; }
.line-editor .actions :deep(.el-button + .el-button) { margin-left: 0; }
.protocol-summary { display: flex; flex-wrap: wrap; align-items: center; gap: 4px; }
.protocol-picker-scroll { max-height: 58vh; overflow-y: auto; padding-right: 6px; }
.access-lines :deep(.el-table__expanded-cell) { padding: 0; }
.line-details {
  box-sizing: border-box;
  width: 100%;
  max-width: 100cqi;
  position: sticky;
  inset-inline-start: 0;
  padding: 12px 16px;
}
@container (max-width: 480px) {
  .form-grid { grid-template-columns: minmax(0, 1fr); }
  .line-details { padding-inline: 8px; }
}
:deep(.editor-expand-cell > .cell) { display: none; }
.line-actions { display: flex; align-items: center; gap: 6px; }
.line-actions .el-button { margin: 0; min-height: 28px; padding-inline: 10px; border-radius: 6px; }
:global(.supply-line-confirmation) {
  display: grid;
  grid-template-columns: max-content minmax(0, 1fr);
  gap: 6px 12px;
  margin: 0 0 12px;
}
:global(.supply-line-confirmation dd) { margin: 0; overflow-wrap: anywhere; }
:global(.supply-line-risk) { color: var(--el-color-danger); margin-bottom: 12px; }
:global(.supply-line-confirm-check) { display: flex; align-items: flex-start; gap: 6px; }
.line-copy { display: flex; align-items: center; gap: 4px; }
.line-copy > span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.line-copy .line-copy-button {
  flex: 0 0 24px;
  width: 24px;
  height: 24px;
  padding: 0;
  border-radius: 4px;
  color: var(--el-text-color-secondary);
}
.line-copy .line-copy-button:not(:disabled):is(:hover, :focus-visible) {
  background-color: var(--el-fill-color-light);
  color: var(--el-color-primary);
}
.line-copy .line-copy-button:disabled { color: var(--el-text-color-disabled); }
.line-action-neutral {
  --el-button-hover-text-color: var(--el-text-color-primary);
  --el-button-hover-border-color: var(--el-border-color-darker);
  --el-button-hover-bg-color: var(--el-fill-color-light);
  --el-button-active-text-color: var(--el-text-color-primary);
  --el-button-active-border-color: var(--el-border-color-darker);
  --el-button-active-bg-color: var(--el-fill-color);
}
</style>
