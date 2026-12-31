import { apiRequest } from "./http";
import { standardModelVersion } from "./standardModels.contract";
import type { SupplierTestProtocolCatalogDTO, SupplierTestProtocolDTO } from "./supplierTestConfigGroups";

export interface AccessLineInput {
  name: string;
  supplier_model_id: string;
  base_url: string;
  api_key: string;
  protocols: SupplierTestProtocolDTO[];
}

export interface AccessLine {
  id: string;
  name: string;
  revision: string;
  supplier_model_id: string;
  base_url: string;
  protocols: SupplierTestProtocolDTO[] | null;
  key_set: boolean;
  can_copy_key: boolean;
  formal_registered: boolean;
  configuration_locked: boolean;
  connection_passed: boolean | null;
  internal_connectivity_passed: boolean;
  latest_internal_connectivity: boolean | null;
  has_stress_report: boolean;
  test_running: boolean;
}

export type DeletedAccessLine = Pick<AccessLine, "id" | "name"> & { deleted_at: string };
export type AccessLineTestCategory = "connectivity" | "stress";
export type AccessLineCopyField = "supplier_model_id" | "base_url" | "api_key";

export interface AccessLineUpdate {
  expected_revision: string;
  name: string;
  connection?: Omit<AccessLineInput, "name">;
}

export interface AccessLineTest {
  job_id: string;
  status: string;
  connection_passed: boolean | null;
}

const base = (id: string) => `/internal/resources/${standardModelVersion(id)}/access-lines`;

export const resourceAccessLinesApi = {
  list(id: string, signal?: AbortSignal) {
    return apiRequest<{ resource_id: string; list: AccessLine[]; deleted: DeletedAccessLine[]; can_add: boolean; can_manage: boolean; can_test: boolean; can_set_supply: boolean; unavailable_reason?: string }>({
      url: base(id), signal, keepServerMessage: true,
    });
  },
  setSupply(id: string, line: AccessLine, enable: boolean, riskAcknowledged: boolean) {
    const url = `${base(id)}/${standardModelVersion(line.id)}/supply`;
    const data = {
      expected_revision: standardModelVersion(line.revision),
      enable,
      external_confirmed: true,
      ...(riskAcknowledged ? { risk_acknowledged: true } : {}),
    };
    return apiRequest<{ id: string; formal_registered: boolean }>({
      method: "PUT", url, data, keepServerMessage: true,
      idempotency: { scope: url, payload: data },
    });
  },
  protocols(signal?: AbortSignal) {
    return apiRequest<SupplierTestProtocolCatalogDTO>({ url: "/internal/test-platform/protocols", signal });
  },
  startTest(id: string, data: AccessLineInput) {
    const url = `${base(id)}/tests`;
    return apiRequest<{ job_id: string }>({
      method: "POST", url, data, keepServerMessage: true,
      idempotency: { scope: url, payload: data },
    });
  },
  testStatus(id: string, job: string, signal?: AbortSignal) {
    return apiRequest<AccessLineTest>({
      url: `${base(id)}/tests/${standardModelVersion(job)}`, signal, keepServerMessage: true,
    });
  },
  save(id: string, data: AccessLineInput & { test_job_id: string }, lifecycle: string) {
    const url = base(id);
    return apiRequest<{ id: string }>({
      method: "POST", url, data, keepServerMessage: true,
      idempotency: { scope: url, payload: data, lifecycle },
    });
  },
  update(id: string, line: string, data: AccessLineUpdate) {
    const url = `${base(id)}/${standardModelVersion(line)}`;
    return apiRequest<{ id: string }>({
      method: "PATCH", url, data, keepServerMessage: true,
      idempotency: { scope: url, payload: data },
    });
  },
  remove(id: string, line: string, revision: string) {
    const url = `${base(id)}/${standardModelVersion(line)}/delete`;
    const data = { expected_revision: revision };
    return apiRequest<{ id: string }>({
      method: "POST", url, data, keepServerMessage: true,
      idempotency: { scope: url, payload: data },
    });
  },
  retest(id: string, line: AccessLine, category: AccessLineTestCategory) {
    const url = `${base(id)}/${standardModelVersion(line.id)}/tests`;
    const data = { expected_revision: line.revision, category };
    return apiRequest<{ job_id: string }>({
      method: "POST", url, data, keepServerMessage: true,
      idempotency: { scope: url, payload: data },
    });
  },
  copyField(id: string, line: AccessLine, field: AccessLineCopyField) {
    return apiRequest<{ value: string }>({
      method: "POST", url: `${base(id)}/${standardModelVersion(line.id)}/copy`,
      data: { expected_revision: line.revision, field }, keepServerMessage: true,
    });
  },
};
