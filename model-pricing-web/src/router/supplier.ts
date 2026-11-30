import type { RouteRecordRaw } from "vue-router";
import SupplierLayout from "../layouts/SupplierLayout.vue";
import SupplierPortalHome from "../views/supplier/SupplierPortalHome.vue";
import SupplierModels from "../views/supplier/SupplierModels.vue";
import SupplierAccountSettings from "../views/supplier/SupplierAccountSettings.vue";
import SupplierSubmissionNew from "../views/supplier/SupplierSubmissionNew.vue";

// 供应商门户只保留 v0.2.3 原型的三模块 ['申报','模型管理','账户设置']
// （Token-Ops-v0.2.3.html：portal?['申报','模型管理','账户设置']）。
// 「供应商侧报价 / 资质提交 / 主体档案 / 新模型申请 / 结算对账」原型里不存在，已删（任务 09 §2.3）。
export const supplierRoutes: RouteRecordRaw = {
  path: "/supplier",
  component: SupplierLayout,
  meta: { requiresAuth: true, portal: "supplier" },
  children: [
    { path: "", redirect: "/supplier/home" },
    {
      path: "home",
      component: SupplierPortalHome,
      meta: { requiresAuth: true, portal: "supplier", routeKey: "supplier.home", title: "申报", menu: true, order: 10 },
    },
    {
      path: "models",
      component: SupplierModels,
      meta: { requiresAuth: true, portal: "supplier", routeKey: "supplier.models", title: "模型管理", menu: true, order: 20 },
    },
    {
      path: "account",
      component: SupplierAccountSettings,
      meta: { requiresAuth: true, portal: "supplier", routeKey: "supplier.account", title: "账户设置", menu: true, order: 30 },
    },
    {
      path: "submissions/new",
      component: SupplierSubmissionNew,
      meta: { requiresAuth: true, portal: "supplier", routeKey: "supplier.submissionNew", title: "发起申报", menu: false, order: 35 },
    },
  ],
};
