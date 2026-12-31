<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { ApiError } from "../../../domain/common";
import {
  workbenchApi,
  type InboxItemDTO,
  type TaskTransferPreview,
  type WorkbenchPersonDTO,
} from "../../../modules/workbench/api/workbench";

const props = defineProps<{ item: InboxItemDTO; title: string }>();
const emit = defineEmits<{ close: []; transferred: [] }>();
const people = ref<WorkbenchPersonDTO[]>([]);
const recipientId = ref<number>();
const preview = ref<TaskTransferPreview>();
const busy = ref(false);
const error = ref("");

const eligible = computed(() => people.value.filter(person =>
  person.customer_handler && person.id !== props.item.assignee_id,
));

function reportError(value: unknown) {
  error.value = value instanceof ApiError ? value.message : "办理人变更失败，请稍后重试。";
}

onMounted(async () => {
  busy.value = true;
  try {
    people.value = await workbenchApi.people();
  } catch (value) {
    reportError(value);
  } finally {
    busy.value = false;
  }
});

async function submit() {
  const nodeId = props.item.transfer_node_id;
  if (!nodeId || !recipientId.value || busy.value) return;
  const selection = { assignee_id: props.item.assignee_id, recipient_id: recipientId.value };
  busy.value = true;
  error.value = "";
  try {
    if (!preview.value) {
      preview.value = await workbenchApi.previewTaskTransfer(nodeId, selection);
      return;
    }
    await workbenchApi.confirmTaskTransfer(nodeId, selection, preview.value.version);
    emit("transferred");
  } catch (value) {
    reportError(value);
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <el-dialog
    :model-value="true"
    :title="title"
    width="min(560px, 94vw)"
    :close-on-click-modal="false"
    :close-on-press-escape="!busy"
    :show-close="!busy"
    @close="emit('close')"
  >
    <el-descriptions :column="1">
      <el-descriptions-item label="待办">{{ item.title }} · {{ item.biz_object }}</el-descriptions-item>
      <el-descriptions-item label="当前办理人">{{ preview?.assignee_name || item.assignee_name }}</el-descriptions-item>
      <el-descriptions-item v-if="preview" label="新办理人">{{ preview.recipient_name }}</el-descriptions-item>
    </el-descriptions>
    <el-form v-if="!preview" label-position="top">
      <el-form-item label="新办理人">
        <el-select
          v-model="recipientId"
          filterable
          :loading="busy"
          :disabled="busy"
          placeholder="选择内部员工"
          no-data-text="没有可选办理人"
        >
          <el-option v-for="person in eligible" :key="person.id" :label="person.name" :value="person.id" />
        </el-select>
      </el-form-item>
    </el-form>
    <el-table v-else :data="preview.items" max-height="280">
      <el-table-column prop="label" label="本次交接的未完成事项" />
    </el-table>
    <el-alert v-if="error" :title="error" type="error" :closable="false" show-icon />
    <template #footer>
      <el-button :disabled="busy" @click="emit('close')">取消</el-button>
      <el-button v-if="preview" :disabled="busy" @click="preview = undefined; error = ''">上一步</el-button>
      <el-button type="primary" :loading="busy" :disabled="!recipientId" @click="submit">
        {{ preview ? "确认" : "下一步" }}
      </el-button>
    </template>
  </el-dialog>
</template>
