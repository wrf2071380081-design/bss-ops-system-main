/**
 * 注册国家或地区（ISO 3166-1 alpha-2，全量 249 项，与后端 supply/country.go 及 0.4.5 原型一致）。
 *
 * 规则：
 *   - CN（中国大陆）→ 国内主体（6%、CNY）
 *   - 其余有效国家/地区（含 HK/MO/TW/SG/US 等）→ 海外主体（0%、USD）
 */
const ALL_ISO_CODES = (
  "AD AE AF AG AI AL AM AO AQ AR AS AT AU AW AX AZ BA BB BD BE BF BG BH BI BJ BL BM BN BO BQ BR BS BT BV BW BY BZ " +
  "CA CC CD CF CG CH CI CK CL CM CN CO CR CU CV CW CX CY CZ DE DJ DK DM DO DZ EC EE EG EH ER ES ET FI FJ FK FM FO FR " +
  "GA GB GD GE GF GG GH GI GL GM GN GP GQ GR GS GT GU GW GY HK HM HN HR HT HU ID IE IL IM IN IO IQ IR IS IT JE JM JO JP " +
  "KE KG KH KI KM KN KP KR KW KY KZ LA LB LC LI LK LR LS LT LU LV LY MA MC MD ME MF MG MH MK ML MM MN MO MP MQ MR MS MT " +
  "MU MV MW MX MY MZ NA NC NE NF NG NI NL NO NP NR NU NZ OM PA PE PF PG PH PK PL PM PN PR PS PT PW PY QA RE RO RS RU RW " +
  "SA SB SC SD SE SG SH SI SJ SK SL SM SN SO SR SS ST SV SX SY SZ TC TD TF TG TH TJ TK TL TM TN TO TR TT TV TW TZ UA UG " +
  "UM US UY UZ VA VC VE VG VI VN VU WF WS YE YT ZA ZM ZW"
).split(" ");

/** 常用国家/地区置顶，其余按中文拼音排序。 */
const PINNED_CODES = ["CN", "HK", "SG", "US", "JP", "GB", "TW", "MO"] as const;

export interface RegistrationCountryOption {
  code: string;
  label: string;
}

function buildCountryOptions(): RegistrationCountryOption[] {
  const displayNames = typeof Intl !== "undefined" && typeof Intl.DisplayNames === "function"
    ? new Intl.DisplayNames(["zh-CN"], { type: "region" })
    : null;
  const labelOf = (code: string) => {
    if (code === "CN") return "中国大陆";
    return displayNames?.of(code) || code;
  };
  const pinnedSet = new Set<string>(PINNED_CODES);
  const pinned: RegistrationCountryOption[] = PINNED_CODES.map((code) => ({
    code,
    label: labelOf(code),
  }));
  const rest: RegistrationCountryOption[] = ALL_ISO_CODES
    .filter((code) => !pinnedSet.has(code))
    .map((code) => ({ code, label: labelOf(code) }))
    .sort((a, b) => a.label.localeCompare(b.label, "zh-CN"));
  return [...pinned, ...rest];
}

export const REGISTRATION_COUNTRY_OPTIONS: RegistrationCountryOption[] = buildCountryOptions();

// 商机与客户档案按原型使用中文地区名及拼音顺序。
export const customerCountries = REGISTRATION_COUNTRY_OPTIONS
  .map(({ code, label }) => ({ code, label: code === "CN" ? "中国" : label }))
  .sort((a, b) => a.label.localeCompare(b.label, "zh-CN"));

const COUNTRY_LABEL_MAP = new Map(REGISTRATION_COUNTRY_OPTIONS.map((item) => [item.code, item.label]));

export function registrationCountryLabel(code?: string): string {
  const norm = (code || "").trim().toUpperCase();
  if (!norm) return "未记录";
  return COUNTRY_LABEL_MAP.get(norm) || norm;
}

export function isDomesticCountry(code: string): boolean {
  return code.trim().toUpperCase() === "CN";
}

export function registrationNumberLabel(code: string): string {
  if (!code) return "企业注册编号";
  return isDomesticCountry(code) ? "企业注册编号（统一社会信用代码）" : "企业注册编号（当地企业注册编号）";
}

export function registrationNumberPlaceholder(code: string): string {
  if (!code) return "请先选择注册国家或地区";
  return isDomesticCountry(code) ? "请输入 18 位统一社会信用代码" : "请输入当地企业注册编号";
}

export function registrationProofLabel(code: string): string {
  if (!code) return "企业证明";
  return isDomesticCountry(code) ? "企业证明（营业执照）" : "企业证明（当地企业注册证明）";
}

export const UNIFIED_CREDIT_CODE_RE = /^[0-9A-HJ-NPQRTUWXY]{18}$/;

export const PROOF_ALLOWED_EXTS = [".pdf", ".png", ".jpg", ".jpeg", ".txt"] as const;
export const PROOF_MAX_BYTES = 10 * 1024 * 1024;
export const PROOF_MAX_COUNT = 10;

export function validateProofFile(file: File): string | null {
  const lower = file.name.toLowerCase();
  const okExt = PROOF_ALLOWED_EXTS.some((ext) => lower.endsWith(ext));
  if (!okExt) return "企业证明仅支持 pdf / png / jpg / jpeg / txt 格式。";
  if (file.size <= 0) return "企业证明文件不能为空。";
  if (file.size > PROOF_MAX_BYTES) return "单个企业证明文件不能超过 10 MB。";
  return null;
}

export async function fileToBase64(file: File): Promise<string> {
  const bytes = new Uint8Array(await file.arrayBuffer());
  let binary = "";
  const chunkSize = 0x8000;
  for (let index = 0; index < bytes.length; index += chunkSize) {
    binary += String.fromCharCode(...bytes.subarray(index, index + chunkSize));
  }
  return btoa(binary);
}
