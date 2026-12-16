<script setup lang="ts">
import { computed, ref } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { catalogUpdates, type CatalogPriceRegion, type CatalogSourceProfile } from "../../../api/agentCatalog";

const props = defineProps<{ vendor: string; label: string; profile: CatalogSourceProfile; canEnable: boolean }>();
const emit = defineEmits<{ enabled: [] }>();
const kinds = { catalog: "模型目录", pricing: "价格", release: "更新公告", api: "API", detail: "模型详情", docs: "文档", mcp: "MCP" };
const urls = ref<string[]>([]);
const region = ref<CatalogPriceRegion | "">(props.profile.priceRegion === "CN_MAINLAND" ? "CN_MAINLAND" : "");
const busy = ref(false);
const ready = computed(() => region.value && props.profile.sources.some(s => s.verified && s.identityEvidence && urls.value.includes(s.url)));
async function enable() {
  if (!props.canEnable || !ready.value || !region.value || busy.value) return;
  busy.value = true;
  try {
    const pending = props.profile.sources.filter(s => !s.verified && urls.value.includes(s.url)).length;
    const message = "启用后，全量和定时抓取将使用「" + props.label + "」的 " + urls.value.length + " 个来源。" +
      (pending ? "其中 " + pending + " 个待核实来源将在后续抓取时访问，请确认均属厂商官网。" : "");
    await ElMessageBox.confirm(message, "启用厂商", { confirmButtonText: "启用厂商", cancelButtonText: "取消" });
    await catalogUpdates.enableVendor(props.vendor, urls.value, region.value);
    ElMessage.success("厂商已启用。");
    emit("enabled");
  } catch (cause) {
    if (cause !== "cancel" && cause !== "close")
      ElMessage.warning(cause instanceof Error ? cause.message : "厂商启用失败，请刷新后重试。");
  } finally { busy.value = false; }
}
</script>

<template>
  <section class="trial-sources" aria-label="试抓来源">
    <strong>{{ profile.confirmed ? "已启用的官网来源" : canEnable ? "确认官网来源" : "试抓来源" }}</strong>
    <span v-if="!profile.confirmed && !profile.sources.some(s => s.identityEvidence)">未取得可核对的官方模型 ID 原文，请核对入口后重新试抓。</span>
    <span v-else-if="canEnable">请至少勾选一项含官方 ID 原文的来源。待核实地址尚未访问。</span>
    <div v-if="profile.sources.length" class="source-list">
      <label v-for="source in profile.sources" :key="source.url">
        <input v-if="canEnable" v-model="urls" type="checkbox" :value="source.url" :disabled="busy" />
        <span>
          <b>{{ kinds[source.kind] }}</b>
          <span :class="{ pending: !source.verified }">{{ source.identityEvidence ? " · 官方 ID 原文" : source.verified ? " · 已核验" : " · 待核实" }}</span>
          <span class="address">{{ source.url }}</span>
          <span v-if="source.kind === 'mcp' && source.verified && source.tools?.length">只读工具 · {{ source.tools.join("、") }}</span>
        </span>
      </label>
    </div>
    <div class="region">
      <strong>价格区域</strong>
      <span v-if="profile.priceRegion === 'CN_MAINLAND'">中国大陆 · 仅人民币公开价</span>
      <select v-else-if="canEnable" v-model="region" aria-label="价格区域" :disabled="busy">
        <option disabled value="">请选择</option>
        <option value="CN_MAINLAND">中国大陆 · 仅人民币公开价</option>
        <option value="INTERNATIONAL">国际</option>
      </select>
      <span v-else>{{ profile.priceRegion === 'INTERNATIONAL' ? '国际' : '试抓时未确定' }}</span>
      <el-button v-if="canEnable" size="small" type="primary" :disabled="!ready" :loading="busy" @click="enable">启用厂商</el-button>
    </div>
    <span v-if="!profile.priceRegion || profile.priceRegion === 'UNKNOWN'">本次价格仅供参考，启用后重新抓取可审核价格。</span>
  </section>
</template>

<style scoped>
.trial-sources{display:grid;gap:6px;padding:10px;margin-top:6px;background:var(--el-fill-color-light);border-radius:6px;color:var(--el-text-color-regular);font-size:12px;line-height:1.5}
.source-list{max-height:230px;overflow:auto;background:var(--el-bg-color);border-radius:4px}
.source-list label{display:flex;align-items:flex-start;gap:7px;padding:6px 9px}
.source-list label+label{border-top:1px solid var(--el-border-color-lighter)}
.source-list input{margin:3px 0 0;accent-color:var(--el-color-primary)}
.address{display:block;overflow-wrap:anywhere;user-select:text}
.pending{color:var(--el-color-warning-dark-2)}
.region{display:flex;align-items:center;gap:8px;flex-wrap:wrap}
.region select{max-width:100%;color:inherit;font:inherit;padding:3px;border:1px solid var(--el-border-color);border-radius:4px;background:var(--el-bg-color)}
.region button{margin-left:auto}
</style>
