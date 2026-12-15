-- 000109：供应商报价审批的「技术办理人 / 商务办理人」
--
-- 产品口径（2026-12-14）：供应商报价审批通过后要有人接着干两件事——
--   技术办理人：供应与资源接入（补压测、做接口配置）
--   商务办理人：给供应商上传合同与授信（**首次才需要派**，已有合同/授信或其正在办理时不重复派）
--
-- 这两个人由领导在审批时指定，审批单本身不新建表，直接挂在 quote_sheet 上：
-- 报价单是这条链路的唯一单据，挂别处反而要再关联一层。
ALTER TABLE quote_sheet
  ADD COLUMN IF NOT EXISTS tech_assignee_id     bigint REFERENCES internal_staff (id),
  ADD COLUMN IF NOT EXISTS business_assignee_id bigint REFERENCES internal_staff (id);

COMMENT ON COLUMN quote_sheet.tech_assignee_id     IS '技术办理人（报价审批通过后做接入/压测/接口配置）';
COMMENT ON COLUMN quote_sheet.business_assignee_id IS '商务办理人（首次申报时上传合同与授信；已有覆盖时为空）';
