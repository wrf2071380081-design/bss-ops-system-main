<script setup lang="ts">
import { computed } from "vue";
import { subjectStatusLabel, type SubjectConflict, type SubjectPool } from "../domain/subjectConflict";

/**
 * 「主体已存在」出口。
 *
 * 只在后端回 400 + data.candidates 时打开；本组件**不判断**是否重复，
 * 只负责展示后端给的候选，并把用户选中的那条交给调用方跳转。
 *
 * actionable=false 用于门户自助注册：匿名用户没有内部档案权限，
 * 只展示候选与指引，不给一个点了会 403 的「打开档案」。
 */
// ⚠️ 必须用 withDefaults 给 actionable 默认 true：
// 缺席的 boolean prop 会被 Vue 强转成 false，导致内部页面上的「打开档案」列整列消失。
const props = withDefaults(defineProps<{
  modelValue: boolean;
  pool: SubjectPool;
  message: string;
  candidates: SubjectConflict[];
  actionable?: boolean;
  hint?: string;
}>(), { actionable: true });
const emit = defineEmits<{
  "update:modelValue": [value: boolean];
  open: [candidate: SubjectConflict];
}>();

const title = computed(() => (props.pool === "SUPPLIER" ? "该供应商主体已存在" : "该客户主体已存在"));
const open = (row: SubjectConflict) => { emit("open", row); emit("update:modelValue", false); };
</script>

<template>
  <el-dialog
    :model-value="modelValue"
    :title="title"
    width="min(720px, 94vw)"
    append-to-body
    destroy-on-close
    @update:model-value="(value: boolean) => emit('update:modelValue', value)"
  >
    <!-- 文案直接用后端的 message：它已经区分「名称冲突 / 编号冲突 / 两者都冲突」，
         前端再拼一遍只会两处漂移。 -->
    <el-alert type="warning" :title="message" :closable="false" show-icon />
    <el-table :data="candidates" row-key="id" size="small" class="duplicate-table" empty-text="暂无候选">
      <el-table-column label="主体名称" min-width="200"><template #default="{ row }"><strong>{{ row.name }}</strong></template></el-table-column>
      <el-table-column label="统一社会信用代码" min-width="200"><template #default="{ row }"><span class="mono">{{ row.registration_no || "未登记" }}</span></template></el-table-column>
      <el-table-column label="状态" width="110"><template #default="{ row }">{{ subjectStatusLabel(row.status) }}</template></el-table-column>
      <el-table-column v-if="actionable !== false" label="操作" width="120">
        <template #default="{ row }"><el-button link type="primary" @click="open(row)">打开档案</el-button></template>
      </el-table-column>
    </el-table>
    <p class="duplicate-hint">
      {{ hint || "同一主体池内名称与企业注册编号唯一。请打开已有档案继续维护；系统不会自动合并或改绑。" }}
    </p>
    <template #footer>
      <el-button @click="emit('update:modelValue', false)">返回修改</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.duplicate-table { margin-top: 12px; }
.duplicate-hint { margin: 10px 0 0; font-size: 12px; color: var(--app-text-muted); }
.mono { font-family: var(--app-font-mono, monospace); }
</style>
