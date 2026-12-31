<script setup lang="ts">
/**
 * 客户建档向导。已建档的客户可从正式报价发起开通申请，审批时指定办理人。
 * 正式入口在 CustomerWorkspace.vue 的客户报价单。
 */
import { onMounted, reactive, ref, watch } from "vue";
import { useRouter } from "vue-router";
import { ElMessage } from "element-plus";
import { customerDetailApi, type CustomerProfileDTO } from "../../../api/customerDetail";
import { ApiError } from "../../../domain/common";
import { workbenchApi, type WorkbenchPersonDTO } from "../../../modules/workbench/api/workbench";
import SubjectDuplicateDialog from "../../../components/SubjectDuplicateDialog.vue";
import { subjectConflictsFrom, type SubjectConflict } from "../../../domain/subjectConflict";

const props = defineProps<{ visible: boolean }>();
const emit = defineEmits<{
  (event: "update:visible", value: boolean): void;
  (event: "created", profile: CustomerProfileDTO): void;
}>();

const router = useRouter();
const duplicateOpen = ref(false), duplicateCandidates = ref<SubjectConflict[]>([]), duplicateMessage = ref("");
function openDuplicateArchive(candidate: SubjectConflict) {
  duplicateOpen.value = false;
  emit("update:visible", false);
  void router.push(`/internal/customers/${candidate.id}`);
}
const message = (value: unknown) =>
  value instanceof ApiError ? value.message : value instanceof Error ? value.message : "操作失败，请稍后重试。";

const step = ref<1 | 2>(1);
const people = ref<WorkbenchPersonDTO[]>([]);
const submitting = ref(false);
const error = ref("");
/** Step1 建成的客户；有值就代表"再也不能回到 Step1 重建"。 */
const created = ref<CustomerProfileDTO>();

/**
 * 商机建档表单（需求 11 §6.3）：**6 个字段**。
 *
 * 客户名称*、注册地区、企业注册编号、联系人、销售负责人*、备注。
 * 不再有：首次业务区域、商务主体属性、结算币种、税率、账期、结算方式——
 * 建出来的是「商机」（established=false），这些商务条件开通后再谈。
 * 注册地区可空：不选就是「未记录」，不推断成国内。
 */
const form = reactive({
  legalName: "",
  ownerSalesOperatorId: "",
  region: "" as "" | "CN" | "OVERSEAS",
  uscc: "",
  contactName: "",
  remark: "",
});

function reset() {
  step.value = 1;
  submitting.value = false;
  error.value = "";
  created.value = undefined;
  Object.assign(form, {
    // 主体属性必选且**不预选**（不能默认国内）；区域/币种由它派生。
    legalName: "", ownerSalesOperatorId: "", region: "",
    uscc: "", contactName: "", remark: "",
  });
}

watch(() => props.visible, value => {
  if (!value) return;
  // 重开时**不能**无条件 reset：Step2 失败后用户关掉再打开是"继续"，不是"重新开始"。
  // 一旦清空 created，就只能重填客户名并撞后端 409「该客户名称已存在」——
  // 提示语承诺的"可直接在本页重试"就成了空话。
  // 想换一个客户建，走 Step2 的「放弃本次，重新建客户」出口（会显式 reset）。
  if (!created.value) {
    reset();
  } else {
    step.value = 2;
  }
  void loadPeople();
});

async function loadPeople() {
  try {
    people.value = await workbenchApi.people();
  } catch {
    people.value = [];
  }
}

const positiveId = (value: string) => /^[1-9]\d*$/.test(value.trim()) && Number.isSafeInteger(Number(value));

function validateStep1() {
  const name = form.legalName.trim();
  if (!name) return "请填写客户名称。";
  if ([...name].length > 128) return "客户名称不能超过 128 个字符。";
  if (!positiveId(form.ownerSalesOperatorId)) return "请选择销售归属。";
  // 注册地区选填（不选 = 未记录）；填了必须是枚举值。
  if (form.region !== "" && form.region !== "CN" && form.region !== "OVERSEAS") return "注册地区只能是国内或海外。";
  return "";
}

async function submitStep1() {
  const invalid = validateStep1();
  if (invalid) {
    error.value = invalid;
    return;
  }
  if (submitting.value || created.value) return;
  error.value = "";
  submitting.value = true;
  try {
    const profile = await customerDetailApi.createCustomer({
      legal_name: form.legalName.trim(),
      subject_type: "COMPANY", // v1 只支持企业主体（个人主体后端直接 400）
      uscc: form.uscc.trim() || undefined,
      // 需求 10：注册地区是唯一权威（分类与币种由后端派生）；需求 11：可空 = 未记录。
      region: form.region || undefined,
      owner_sales_operator_id: Number(form.ownerSalesOperatorId),
      // 需求 11：新增了这两个字段（6 字段里的联系人 / 备注），税率不再在这里填。
      contact_name: form.contactName.trim() || undefined,
      remark: form.remark.trim() || undefined,
      reason: "新增商机",
    });
    created.value = profile;
    step.value = 2;
    emit("created", profile);
  } catch (value) {
    // 查重命中：后端 400 + data.candidates，换成"选择已有档案"出口；
    // 其余错误（含候选结构不符）仍按原样展示后端文案。
    const candidates = subjectConflictsFrom(value);
    if (candidates.length) {
      duplicateCandidates.value = candidates;
      duplicateMessage.value = message(value);
      duplicateOpen.value = true;
      return;
    }
    error.value = message(value);
  } finally {
    submitting.value = false;
  }
}

// 明确出口：用户确实想放弃这个已创建的客户、重新建一个新的时才清空。
// 没有这个出口，重开后会一直停在 Step2，用户被锁在"只能重试当前客户"里，同样是死路。
function abandonAndRestart() {
  reset();
  ElMessage.info("已清空本次填写，可以重新创建客户。");
}

function gotoDetailLater() {
  const profile = created.value;
  emit("update:visible", false);
  if (profile) void router.push({ path: `/internal/customers/${profile.id}`, query: { tab: "onboarding" } });
}

function close() {
  if (submitting.value) return;
  const profile = created.value;
  emit("update:visible", false);
  if (profile && step.value === 2) {
    ElMessage.info(`客户「${profile.legal_name}」已创建；开通尚未完成，可稍后在客户详情继续发起。`);
  }
}

onMounted(() => { void loadPeople(); });
</script>

<template>
  <el-dialog
    :model-value="visible"
    title="新建客户"
    width="min(1000px, 96vw)"
    :close-on-click-modal="false"
    :show-close="!submitting"
    @update:model-value="close"
  >
    <el-steps :active="step - 1" finish-status="success" align-center class="steps">
      <el-step title="客户信息" description="建客户档案" />
      <el-step title="建档完成" />
    </el-steps>

    <!-- ================= Step 1 ================= -->
    <template v-if="step === 1">
      <el-form label-position="top" :disabled="submitting">
        <div class="form-grid">
          <el-form-item label="客户名称 *">
            <el-input v-model="form.legalName" maxlength="128" show-word-limit placeholder="营业执照上的企业名称" />
          </el-form-item>
          <el-form-item label="销售归属 *">
            <el-select v-model="form.ownerSalesOperatorId" filterable placeholder="选择销售" class="full">
              <el-option v-for="person in people" :key="person.id" :label="person.name" :value="String(person.id)" />
            </el-select>
          </el-form-item>
          <el-form-item label="注册地区">
            <el-radio-group v-model="form.region">
              <el-radio value="CN">中国</el-radio>
              <el-radio value="OVERSEAS">海外</el-radio>
              <el-radio value="">未记录</el-radio>
            </el-radio-group>
            <div class="hint">选填。不选就是「未记录」，不推断成国内；主体分类与结算币种由它派生。</div>
          </el-form-item>
          <el-form-item label="企业注册编号">
            <el-input v-model="form.uscc" maxlength="18" placeholder="统一社会信用代码，选填" />
          </el-form-item>
          <el-form-item label="联系人">
            <el-input v-model="form.contactName" maxlength="64" placeholder="选填" />
          </el-form-item>
          <el-form-item label="备注">
            <el-input v-model="form.remark" maxlength="500" placeholder="选填" />
          </el-form-item>
        </div>
      </el-form>
      <div class="hint">建出来的是「商机」：正式开通后才转「合作」。客户主体类型当前仅支持企业（个人主体待后续开放）。重名会直接提示，不会建出重复客户。</div>
    </template>

    <!-- ================= Step 2 ================= -->
    <template v-else>
      <el-alert
        v-if="created"
        type="success"
        show-icon
        :closable="false"
        class="created-alert"
        :title="`客户「${created.legal_name}」已创建（#${created.id}）`"
        description="请从已导出的正式报价发起开通申请。"
      />
      <div class="step-actions">
        <el-button text @click="abandonAndRestart">放弃本次，重新建客户</el-button>
        <el-button text @click="gotoDetailLater">前往客户详情</el-button>
      </div>
    </template>

    <el-alert v-if="error" :title="error" type="error" show-icon :closable="false" class="form-error" />

    <template #footer>
      <template v-if="step === 1">
        <el-button :disabled="submitting" @click="close">取消</el-button>
        <el-button type="primary" :loading="submitting" @click="submitStep1">创建并继续</el-button>
      </template>
      <template v-else>
        <el-button :disabled="submitting" @click="close">关闭</el-button>
      </template>
    </template>
  </el-dialog>
  <SubjectDuplicateDialog v-model="duplicateOpen" pool="CUSTOMER" :message="duplicateMessage" :candidates="duplicateCandidates" @open="openDuplicateArchive" />
</template>

<style scoped>
.steps { margin-bottom: 20px; }
.form-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px 20px; }
.full { width: 100%; }
.hint { color: var(--app-text-muted); font-size: 12px; margin-top: 4px; }
.created-alert { margin-bottom: 14px; }
.step-actions { display: flex; justify-content: flex-end; margin-top: 8px; }
.form-error { margin-top: 12px; }
@media (max-width: 1200px) { .form-grid { grid-template-columns: minmax(0, 1fr); } }
</style>
