<script setup lang="ts">
import { computed } from "vue";
import { REGISTRATION_COUNTRY_OPTIONS } from "../../../domain/registrationCountries";

const country = defineModel<string>({ default: "" });
defineProps<{ deploymentNode?: string }>();

const validCountry = computed(() => REGISTRATION_COUNTRY_OPTIONS.some(option => option.code === country.value));
const domestic = computed(() => country.value === "CN");
</script>

<template>
  <el-form-item label="注册国家或地区">
    <el-select v-model="country" filterable clearable :value-on-clear="''" placeholder="请选择国家或地区" style="width: 100%">
      <el-option v-for="option in REGISTRATION_COUNTRY_OPTIONS" :key="option.code" :label="option.label" :value="option.code" />
    </el-select>
  </el-form-item>
  <el-form-item v-if="deploymentNode !== undefined" label="部署节点">
    <el-input :model-value="deploymentNode === 'CN' ? '国内' : deploymentNode === 'OVERSEAS' ? '海外' : '待核对'" readonly />
  </el-form-item>
  <el-form-item label="主体分类">
    <el-input :model-value="validCountry ? (domestic ? '国内主体' : '海外主体') : '待核对'" readonly />
  </el-form-item>
  <el-form-item label="税率">
    <el-input :model-value="validCountry ? (domestic ? '6%' : '0%') : '待核对'" readonly />
  </el-form-item>
  <el-form-item label="企业默认结算币种">
    <el-input :model-value="validCountry ? (domestic ? 'CNY' : 'USD') : '待核对'" readonly />
  </el-form-item>
</template>
