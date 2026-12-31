<script setup lang="ts">
import { computed } from "vue";
import Decimal from "decimal.js";
import type { QuoteForEditLineDTO, QuoteForEditPriceItemDTO } from "../../../api/customerQuotes";
import { priceUnitText } from "../../../api/customerQuoteApproval";

const props = defineProps<{ line: QuoteForEditLineDTO; hasSnapshot?: boolean }>();
const region = computed(() => props.line.region === "CN" ? "国内" : props.line.region === "OVERSEAS" ? "海外" : "待核对");
const base = computed(() => props.line.price_items.find(item => item.item_key === props.line.amount_base_key));
const amount = (s?: string) => s && /^\d+(\.\d+)?$/.test(s) ? new Decimal(s) : null;
const difference = computed(() => {
  const actual = amount(base.value?.unit_price);
  const entered = amount(props.line.amount_input);
  return actual && entered ? actual.minus(entered).toFixed() : "待核对";
});
function unitPrice(item: QuoteForEditPriceItemDTO, value?: string) {
  const unit = priceUnitText({ ...item, key: item.item_key, price: item.unit_price });
  return value ? [value, item.currency, unit && "/ " + unit].filter(Boolean).join(" ") : "未记录";
}
function lowMargin(item: QuoteForEditPriceItemDTO) {
  const sale = amount(item.unit_price);
  const cost = amount(item.purchase_price);
  return sale?.gt(0) && cost?.gte(sale.times("0.97"));
}
</script>

<template>
  <div class="billing-snapshot">
    <template v-if="hasSnapshot">
      <p>估算供货来源 {{ line.supplier_name || "未记录" }} · {{ region }}平台</p>
      <details v-if="line.resource_id"><summary>原来源标识</summary>{{ line.resource_id }}</details>
      <p v-if="line.amount_input">
        基准金额输入 {{ line.amount_input }} · 实际基准单价 {{ base ? unitPrice(base, base.unit_price) : "待核对" }} · 取整差异 {{ difference }}
      </p>
    </template>
    <p v-if="!line.price_items.length">完整计费依据未记录</p>
    <template v-else>
      <p>适用区域：{{ region }}</p>
      <div class="scroll">
        <table aria-label="报价计费明细">
          <thead><tr>
            <th>计费项目</th><th>适用条件</th>
            <template v-if="hasSnapshot"><th>官方基准价</th><th>采购价</th></template>
            <th>销售价</th><th v-if="hasSnapshot">毛利率</th>
          </tr></thead>
          <tbody>
            <tr v-for="item in line.price_items" :key="item.item_key">
              <td>{{ item.label || item.item_key }}</td><td>{{ item.condition || "未记录" }}</td>
              <template v-if="hasSnapshot">
                <td>{{ unitPrice(item, item.official_price || item.amount) }}</td>
                <td>{{ item.purchase_price ? unitPrice(item, item.purchase_price) : "无可比价格" }}</td>
              </template>
              <td>{{ unitPrice(item, item.unit_price) }}</td>
              <td v-if="hasSnapshot" class="margin" :class="{ danger: lowMargin(item) }">{{ item.gross_margin ? item.gross_margin + "%" : "待核对" }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>
  </div>
</template>

<style scoped>
.billing-snapshot { font-size: 12px; line-height: 1.55; color: var(--app-text-secondary); }
p { margin: 8px 0; }
summary { cursor: pointer; }
.scroll { overflow-x: auto; max-width: 100%; }
table { width: 100%; min-width: 640px; border-collapse: collapse; text-align: left; }
th, td { padding: 8px 10px; border-bottom: 1px solid var(--app-border); overflow-wrap: anywhere; }
th { font-weight: 400; white-space: nowrap; background: var(--app-surface-muted); }
.margin { white-space: nowrap; }
.danger { color: var(--el-color-danger); }
</style>
