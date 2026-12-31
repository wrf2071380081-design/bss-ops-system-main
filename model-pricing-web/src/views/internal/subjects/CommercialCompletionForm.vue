<script setup lang="ts">
import { ref, watch } from "vue";

const props = defineProps<{
  nodeId: string | number;
  ready: boolean;
  busy: boolean;
  error?: string;
}>();
const emit = defineEmits<{ confirm: [reason: string] }>();
const reason = ref("");
const attested = ref(false);

watch(() => [props.nodeId, props.ready], () => { attested.value = false; });
watch(() => props.nodeId, () => { reason.value = ""; });

function confirm() {
  if (props.ready && !props.busy && attested.value && reason.value.trim()) {
    emit("confirm", reason.value.trim());
  }
}
</script>

<template>
  <el-form class="commercial-confirmation" label-position="top" @submit.prevent="confirm">
    <el-alert v-if="!ready" title="请补齐本批适用平台的合同与授信资料。" type="warning" :closable="false" />
    <el-form-item label="商务完成说明">
      <el-input v-model="reason" :disabled="busy" maxlength="200" type="textarea" :rows="2" />
    </el-form-item>
    <el-checkbox v-model="attested" :disabled="!ready || busy">已核对合同与授信，确认商务办理完成</el-checkbox>
    <el-alert v-if="error" :title="error" type="error" :closable="false" show-icon />
    <div><el-button type="primary" native-type="submit" :loading="busy" :disabled="!ready || !attested || !reason.trim()">确认商务完成</el-button></div>
  </el-form>
</template>

<style scoped>
.commercial-confirmation { display: grid; gap: 10px; margin-top: 14px; max-width: 540px; }
.el-form-item { margin-bottom: 0; }
</style>
