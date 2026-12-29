<script setup lang="ts">
/**
 * 合同与授信办理（客户侧）——对齐原型的极简弹窗：
 *   抬头进度摘要 → 本次开通的模型（只读）→ 上传合同资料 / 上传授信资料 →
 *   说明 → 勾选「已完成合同与授信并上传资料」→ 确认商务完成。
 *
 * 合同按适用范围、金额和结算币种登记。授信按平台和币种区分版本。
 * 归档、作废和历史查询保留在档案页。
 *
 * 模型清单来自客户「接入模型」投影（报价审批通过即出现），不是 flow.models——
 * 审批建流程时不写模型明细（那时还没有供应来源），从 flow 取会是空表。
 */
import { computed, ref, watch } from "vue";
import { ElMessage } from "element-plus";
import {
  customerDetailApi,
  type OnboardingModelRowDTO,
  type OnboardingFlowDTO,
  type OnboardingNodeDTO,
} from "../../../api/customerDetail";
import { normalizeF12CreditInput, type F12Platform } from "../../../api/f12SupplierRecords.contract";
import { f12SubjectRecordsApi } from "../../../api/f12SupplierRecords";
import { ApiError } from "../../../domain/common";

const props = defineProps<{
  visible: boolean;
  customerId: string;
  customerName: string;
  /** 开通流程 id：抬头标题用（原型「合同与授信 · 11」）。 */
  flowId?: number;
  /** CONTRACT 节点 id：完成动作打在这个节点上。 */
  nodeId: number | null;
  /** 只用来取「负责人」这一句，不再渲染节点表。 */
  nodes: OnboardingNodeDTO[];
  /** 本次开通的模型（客户「接入模型」投影：报价批准即出现）。 */
  models: OnboardingModelRowDTO[];
  canManage: boolean;
}>();

const emit = defineEmits<{
  (event: "update:visible", value: boolean): void;
  (event: "completed", flow: OnboardingFlowDTO): void;
}>();

const message = (value: unknown) =>
  value instanceof ApiError ? value.message : value instanceof Error ? value.message : "操作失败，请稍后重试。";

const busy = ref(false);
const note = ref("");
const attested = ref(false);
const error = ref("");

/**
 * 合同与授信资料是否齐备。
 *
 * 判据与后端 CustomerBusinessDocsReady 一致、也与原型一致：
 *   合同：最新版本有编号 + 有附件；授信：最新版本有编号 + 有附件 + 额度 > 0。
 * **不要求先归档**——原型里没有归档动作，「已归档」只是状态标签。
 * seen 用来区分「压根没传」和「传了但缺编号/附件」，不然界面会把已有档案说成「未上传」。
 */
const checking = ref(false);
const contractOk = ref(false);
const creditOk = ref(false);
const contractSeen = ref(false);
const creditSeen = ref(false);
const docsReady = computed(() => contractOk.value && creditOk.value);
const contractLabel = computed(() => (contractOk.value ? "已登记" : contractSeen.value ? "待补编号/附件" : "未上传"));
const creditLabel = computed(() => (creditOk.value ? "已登记" : creditSeen.value ? "待补编号/附件" : "未上传"));

const contractNode = computed(() => props.nodes.find(node => node.key === "CONTRACT"));
const assigneeName = computed(() => contractNode.value?.assignee_name || "—");

const modelRows = computed(() => props.models.map(row => ({
  ...row,
  progress: ({ PENDING: "待技术确认", OPENED: "已开通", CANCELED: "已取消", WAITING_BUSINESS: "待商务完成" } as Record<string, string>)[row.status || ""] || "待核对",
})));
const openedCount = computed(() => modelRows.value.filter(row => row.status === "OPENED").length);
const canceledCount = computed(() => modelRows.value.filter(row => row.status === "CANCELED").length);

const targetPlatform = computed<F12Platform | "">(() => {
  const region = props.models.find(row => row.region)?.region;
  return region === "CN" || region === "OVERSEAS" ? region : "";
});
async function checkDocs() {
  error.value = "";
  if (!props.customerId) return;
  checking.value = true;
  try {
    const [contracts, credits] = await Promise.all([
      f12SubjectRecordsApi.contracts("CUSTOMER", props.customerId),
      f12SubjectRecordsApi.credits("CUSTOMER", props.customerId),
    ]);
    const latest = contracts.list.filter(item => item.is_latest && item.status !== "ARCHIVED" && (!targetPlatform.value || item.applies_to_platforms?.some(platform => platform === targetPlatform.value)));
    const current = (credits.current ?? []).filter(item => item.direction === "US_TO_CUSTOMER" && (!targetPlatform.value || item.platform === targetPlatform.value));
    contractSeen.value = latest.length > 0;
    creditSeen.value = current.some(item => item.record);
    contractOk.value = latest.some(item => item.document_no?.trim() && (item.has_attachment || item.file_id?.trim()));
    creditOk.value = current.some(({ record, status }) => status === "AVAILABLE" && record && record.status !== "ARCHIVED"
      && record.document_no?.trim() && record.file_id?.trim() && Number(record.amount) > 0);
  } catch {
    contractOk.value = false;
    creditOk.value = false;
    contractSeen.value = false;
    creditSeen.value = false;
  } finally {
    checking.value = false;
  }
}

watch(() => props.visible, visible => {
  if (!visible) return;
  contractOpen.value = false;
  creditOpen.value = false;
  resetContractForm();
  resetCreditForm();
  error.value = "";
  note.value = "";
  attested.value = false;
  contractOk.value = false;
  creditOk.value = false;
  contractSeen.value = false;
  creditSeen.value = false;
  void checkDocs();
});

// ---------------- 上传合同资料（字段与供应商面板一致） ----------------
const contractOpen = ref(false);
const contractSaving = ref(false);
const contractError = ref("");
const contractForm = ref({ amount: "", documentName: "", documentNo: "", reason: "", settlementCurrency: "", platforms: [] as F12Platform[] });
const contractFile = ref<File | null>(null);

function resetContractForm() {
  contractForm.value = {
    amount: "",
    documentName: "",
    documentNo: "",
    reason: "",
    settlementCurrency: "", platforms: targetPlatform.value ? [targetPlatform.value] : [],
  };
  contractFile.value = null;
  contractError.value = "";
}

function openContractUpload() {
  if (!props.canManage) return;
  resetContractForm();
  contractOpen.value = true;
}

function onContractFileChange(event: Event) {
  const input = event.target as HTMLInputElement;
  const file = input.files?.[0] ?? null;
  if (!file) { contractFile.value = null; return; }
  if (file.size < 1 || file.size > 2 * 1024 * 1024) {
    contractFile.value = null;
    input.value = "";
    contractError.value = "附件必须在 1 字节到 2 MiB 之间。";
    return;
  }
  if (!/\.(docx?|pdf|png|jpe?g)$/i.test(file.name)) {
    contractFile.value = null;
    input.value = "";
    contractError.value = "仅支持 Word（.doc、.docx）、PDF、PNG 或 JPEG 附件。";
    return;
  }
  contractError.value = "";
  contractFile.value = file;
}

/** 同编号合同可修订，其他合同独立登记。 */
async function saveContract() {
  if (contractSaving.value) return;
  if (!contractForm.value.documentName.trim() || !contractForm.value.documentNo.trim()) {
    contractError.value = "请填写资料名称和资料编号。";
    return;
  }
  if (!contractForm.value.settlementCurrency) { contractError.value = "请选择合同结算币种。"; return; }
  if (!contractFile.value) { contractError.value = "首次登记必须上传附件（PDF / PNG / JPEG，≤2MB）。"; return; }
  contractSaving.value = true;
  contractError.value = "";
  try {
    const subjectID = props.customerId;
    const reason = contractForm.value.reason.trim() || "上传合同资料";
    const uploaded = await f12SubjectRecordsApi.uploadAttachment(
      "CUSTOMER", subjectID, "CONTRACT", contractFile.value, reason, crypto.randomUUID(),
    );
    const input = {
      subjectType: "CUSTOMER" as const,
      subjectID,
      documentName: contractForm.value.documentName,
      documentNo: contractForm.value.documentNo,
      fileID: uploaded.id,
      settlementCurrency: contractForm.value.settlementCurrency,
      appliesToPlatforms: [...contractForm.value.platforms],
      ...(contractForm.value.amount.trim() ? { amount: contractForm.value.amount.trim() } : {}),
      reason,
    };
    const before = await f12SubjectRecordsApi.contracts("CUSTOMER", subjectID);
    const latest = before.list.find(item => item.is_latest && item.document_no?.trim() === input.documentNo.trim());
    if (latest?.contract_key) {
      await f12SubjectRecordsApi.reviseContract(latest.contract_key, latest.version, input, crypto.randomUUID());
    } else {
      await f12SubjectRecordsApi.createContract(input, crypto.randomUUID());
    }
    // 不再自动归档：原型里没有归档动作，完成 CONTRACT 只要求编号 + 附件 + 额度。
    // 归档保留为「合同与授信」档案页的独立维护动作，不再挂在办理链路上。
    contractOpen.value = false;
    await checkDocs();
    ElMessage.success("合同资料已登记。");
  } catch (value) {
    contractError.value = message(value);
  } finally {
    contractSaving.value = false;
  }
}

// ---------------- 上传授信资料（字段与供应商面板一致） ----------------
const creditOpen = ref(false);
const creditSaving = ref(false);
const creditError = ref("");
const creditForm = ref({ amount: "", documentName: "", documentNo: "", reason: "", currency: "", platform: "" as F12Platform | "" });
const creditFile = ref<File | null>(null);

function resetCreditForm() {
  creditForm.value = {
    amount: "",
    documentName: "",
    documentNo: "",
    reason: "",
    currency: "", platform: targetPlatform.value,
  };
  creditFile.value = null;
  creditError.value = "";
}

function openCreditUpload() {
  if (!props.canManage) return;
  resetCreditForm();
  creditOpen.value = true;
}

function onCreditFileChange(event: Event) {
  const input = event.target as HTMLInputElement;
  const file = input.files?.[0] ?? null;
  if (!file) { creditFile.value = null; return; }
  if (file.size < 1 || file.size > 2 * 1024 * 1024) {
    creditFile.value = null;
    input.value = "";
    creditError.value = "附件必须在 1 字节到 2 MiB 之间。";
    return;
  }
  if (!/\.(docx?|pdf|png|jpe?g)$/i.test(file.name)) {
    creditFile.value = null;
    input.value = "";
    creditError.value = "仅支持 Word（.doc、.docx）、PDF、PNG 或 JPEG 附件。";
    return;
  }
  creditError.value = "";
  creditFile.value = file;
}

async function saveCredit() {
  if (creditSaving.value) return;
  if (!creditForm.value.documentName.trim() || !creditForm.value.documentNo.trim() || !creditForm.value.amount.trim()) {
    creditError.value = "请填写资料名称、资料编号和授信额度。";
    return;
  }
  const platform = creditForm.value.platform;
  if (!platform || !creditForm.value.currency) { creditError.value = "请选择适用业务平台和授信币种。"; return; }
  if (!creditFile.value) { creditError.value = "每个授信版本都需提供对应依据附件。"; return; }
  creditSaving.value = true;
  creditError.value = "";
  try {
    const subjectID = props.customerId;
    const reason = creditForm.value.reason.trim() || "上传授信资料";
    const { amount, currency } = normalizeF12CreditInput(creditForm.value.amount, creditForm.value.currency);
    const uploaded = await f12SubjectRecordsApi.uploadAttachment(
      "CUSTOMER", subjectID, "CREDIT", creditFile.value, reason, crypto.randomUUID(),
    );
    const before = await f12SubjectRecordsApi.credits("CUSTOMER", subjectID);
    const current = before.current?.find(item => item.direction === "US_TO_CUSTOMER" && item.currency === currency && item.platform === platform);
    await f12SubjectRecordsApi.addCreditVersion({
      subjectType: "CUSTOMER",
      subjectID,
      direction: "US_TO_CUSTOMER",
      amount,
      platform,
      currency,
      documentName: creditForm.value.documentName,
      documentNo: creditForm.value.documentNo,
      fileID: uploaded.id,
      expectedVersion: current?.latest_version ?? current?.record?.version ?? 0,
      reason,
    }, crypto.randomUUID());
    creditOpen.value = false;
    await checkDocs();
    ElMessage.success("授信资料已上传。");
  } catch (value) {
    creditError.value = message(value);
  } finally {
    creditSaving.value = false;
  }
}

// ---------------- 确认商务完成 ----------------
async function submit() {
  if (busy.value || !props.nodeId) return;
  if (!docsReady.value) {
    const missing = [
      contractOk.value ? "" : "合同资料（编号 + 附件）",
      creditOk.value ? "" : "授信资料（编号 + 附件 + 额度 > 0）",
    ].filter(Boolean).join("、");
    error.value = `还差：${missing}，请先用上面两个按钮登记。`;
    return;
  }
  if (!attested.value) { error.value = "请勾选「已完成合同与授信并上传资料」后再确认。"; return; }
  if (!note.value.trim()) { error.value = "请填写说明（例如：合同已用印、授信额度已确认）。"; return; }
  busy.value = true;
  error.value = "";
  try {
    const flow = await customerDetailApi.completeNode(props.nodeId, { reason: note.value.trim() });
    ElMessage.success("合同与授信已完成，工作台待办已结束。");
    emit("completed", flow);
    emit("update:visible", false);
  } catch (value) {
    error.value = message(value);
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <el-dialog
    :model-value="visible"
    :title="flowId ? `合同与授信 · ${flowId}` : '合同与授信'"
    width="min(1080px, 94vw)"
    :close-on-click-modal="false"
    destroy-on-close
    @update:model-value="(value: boolean) => emit('update:visible', value)"
  >
    <div class="contract-dialog">
      <p class="headline">
        进行中 · 接入中：{{ openedCount }} 个已开通、{{ canceledCount }} 个已取消 · 负责人 {{ assigneeName }}。
        本平台登记实际结果，生产操作由人员另外完成。
      </p>

      <el-table :data="modelRows" size="small" class="grid" empty-text="本次开通还没有模型">
        <el-table-column label="模型" min-width="220" prop="model_name" />
        <el-table-column label="进度" width="120">
          <template #default="{ row }">{{ row.progress }}</template>
        </el-table-column>
        <el-table-column label="供应来源" min-width="180">
          <template #default="{ row }">{{ row.supplier_name || "未登记" }}</template>
        </el-table-column>
        <el-table-column label="上架平台" width="125">
          <template #default="{ row }">{{ row.region === "CN" ? "国内平台" : row.region === "OVERSEAS" ? "海外平台" : "待核对" }}</template>
        </el-table-column>
      </el-table>

      <div class="uploads">
        <el-button :disabled="!canManage" @click="openContractUpload">上传合同资料</el-button>
        <el-button :disabled="!canManage" @click="openCreditUpload">上传授信资料</el-button>
        <span class="doc-state">
          合同：<b :class="contractOk ? 'ok' : 'pending'">{{ contractLabel }}</b>
          · 授信：<b :class="creditOk ? 'ok' : 'pending'">{{ creditLabel }}</b>
        </span>
      </div>

      <div class="field">
        <div class="field-label">说明</div>
        <el-input v-model="note" type="textarea" :rows="4" maxlength="200" show-word-limit
          placeholder="本次办理说明（必填）：例如合同已用印、授信额度已确认" />
      </div>

      <el-checkbox v-model="attested" :disabled="!canManage">已完成合同与授信并上传资料</el-checkbox>

      <el-alert v-if="error" :title="error" type="error" show-icon :closable="false" />
    </div>

    <template #footer>
      <el-button @click="emit('update:visible', false)">关闭</el-button>
      <el-button type="primary" :loading="busy" :disabled="!canManage || checking" @click="submit">确认商务完成</el-button>
    </template>

    <!-- 上传合同资料：与供应商模型申报同一套表单 -->
    <el-dialog
      v-model="contractOpen"
      append-to-body
      title="上传合同资料"
      width="min(860px, 94vw)"
      destroy-on-close
      :close-on-click-modal="false"
      :close-on-press-escape="!contractSaving"
      :show-close="!contractSaving"
    >
      <el-alert v-if="contractError" type="error" :title="contractError" :closable="false" />
      <el-form label-position="top" :disabled="contractSaving" @submit.prevent="saveContract">
        <div class="f12-form-grid">
          <el-form-item label="资料名称">
            <el-input v-model="contractForm.documentName" maxlength="128" :disabled="contractSaving" aria-label="资料名称" />
          </el-form-item>
          <el-form-item label="资料编号">
            <el-input v-model="contractForm.documentNo" maxlength="128" :disabled="contractSaving" aria-label="资料编号" />
          </el-form-item>
          <el-form-item label="适用业务平台">
            <el-select v-model="contractForm.platforms" multiple placeholder="可多选，不选表示未登记" :disabled="contractSaving || !!targetPlatform" aria-label="合同适用业务平台">
              <el-option label="国内平台" value="CN" /><el-option label="海外平台" value="OVERSEAS" />
            </el-select>
          </el-form-item>
          <el-form-item label="合同结算币种" required>
            <el-select v-model="contractForm.settlementCurrency" :disabled="contractSaving" aria-label="合同结算币种" style="width: 100%">
              <el-option label="人民币 CNY" value="CNY" />
              <el-option label="美元 USD" value="USD" />
            </el-select>
          </el-form-item>
          <el-form-item label="合同金额（选填）">
            <el-input v-model="contractForm.amount" inputmode="decimal" :disabled="contractSaving" aria-label="合同金额" />
          </el-form-item>
          <el-form-item label="附件上传">
            <input class="f12-file" type="file" accept=".doc,.docx,.pdf,.png,.jpg,.jpeg" :disabled="contractSaving" @change="onContractFileChange">
            <small>2 MB 以内；{{ contractFile?.name || "首次登记必须上传附件" }}</small>
          </el-form-item>
          <el-form-item label="备注" class="full">
            <el-input v-model="contractForm.reason" type="textarea" :rows="2" maxlength="500" :disabled="contractSaving" aria-label="备注" />
          </el-form-item>
        </div>
      </el-form>
      <template #footer>
        <el-button :disabled="contractSaving" @click="contractOpen = false">取消</el-button>
        <el-button type="primary" :loading="contractSaving" @click="saveContract">保存资料</el-button>
      </template>
    </el-dialog>

    <!-- 上传授信资料：与供应商模型申报同一套表单 -->
    <el-dialog
      v-model="creditOpen"
      append-to-body
      title="上传授信资料"
      width="min(860px, 94vw)"
      destroy-on-close
      :close-on-click-modal="false"
      :close-on-press-escape="!creditSaving"
      :show-close="!creditSaving"
    >
      <el-alert v-if="creditError" type="error" :title="creditError" :closable="false" />
      <el-form label-position="top" :disabled="creditSaving" @submit.prevent="saveCredit">
        <div class="f12-form-grid">
          <el-form-item label="资料名称">
            <el-input v-model="creditForm.documentName" maxlength="128" :disabled="creditSaving" aria-label="资料名称" />
          </el-form-item>
          <el-form-item label="资料编号">
            <el-input v-model="creditForm.documentNo" maxlength="128" :disabled="creditSaving" aria-label="资料编号" />
          </el-form-item>
          <el-form-item label="适用业务平台" required>
            <el-select v-model="creditForm.platform"  :disabled="creditSaving || !!targetPlatform" aria-label="授信适用业务平台">
              <el-option label="国内平台" value="CN" /><el-option label="海外平台" value="OVERSEAS" />
            </el-select>
          </el-form-item>
          <el-form-item label="授信币种" required>
            <el-select v-model="creditForm.currency" :disabled="creditSaving" aria-label="授信币种" style="width: 100%">
              <el-option label="人民币 CNY" value="CNY" />
              <el-option label="美元 USD" value="USD" />
            </el-select>
          </el-form-item>
          <el-form-item :label="creditForm.currency ? '授信额度（' + creditForm.currency + '）' : '授信额度'" required>
            <el-input v-model="creditForm.amount" inputmode="decimal" placeholder="正数，最多两位小数" :disabled="creditSaving" aria-label="授信额度" />
          </el-form-item>
          <el-form-item label="附件上传">
            <input class="f12-file" type="file" accept=".doc,.docx,.pdf,.png,.jpg,.jpeg" :disabled="creditSaving" @change="onCreditFileChange">
            <small>2 MB 以内；{{ creditFile?.name || "每个授信版本都需提供对应依据附件" }}</small>
          </el-form-item>
          <el-form-item label="备注" class="full">
            <el-input v-model="creditForm.reason" type="textarea" :rows="2" maxlength="500" :disabled="creditSaving" aria-label="备注" />
          </el-form-item>
        </div>
      </el-form>
      <template #footer>
        <el-button :disabled="creditSaving" @click="creditOpen = false">取消</el-button>
        <el-button type="primary" :loading="creditSaving" @click="saveCredit">保存资料</el-button>
      </template>
    </el-dialog>
  </el-dialog>
</template>

<style scoped>
.contract-dialog { display: flex; flex-direction: column; gap: 12px; }
.headline { font-size: 12px; color: var(--app-text-muted); margin: 0; }
.grid { width: 100%; }
.uploads { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; }
.doc-state { font-size: 12px; color: var(--app-text-muted); }
.doc-state .ok { color: var(--el-color-success); }
.doc-state .pending { color: var(--el-color-warning); }
.field-label { font-size: 13px; color: var(--app-text-muted); margin-bottom: 6px; }
/* 与供应商 F12 面板同一套栅格：两列 + 备注整行 */
.f12-form-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 4px 16px; }
.f12-form-grid .full { grid-column: 1 / -1; }
.f12-form-grid :deep(.el-form-item) { margin-bottom: 14px; }
.f12-file { width: 100%; padding: 5px 0; }
.f12-form-grid small { display: block; color: var(--app-text-muted); font-size: 12px; }
@media (max-width: 640px) { .f12-form-grid { grid-template-columns: 1fr; } }
</style>
