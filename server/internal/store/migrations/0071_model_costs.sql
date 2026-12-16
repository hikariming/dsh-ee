-- 模型价格与每次调用的费用快照。价格单位为「元 / 百万 token」；usage_logs.cost 在记账时按当时价格写入，便于后续按月分摊。
ALTER TABLE models
  ADD COLUMN input_price        DECIMAL(18,6) NOT NULL DEFAULT 0,
  ADD COLUMN output_price       DECIMAL(18,6) NOT NULL DEFAULT 0,
  ADD COLUMN cached_input_price DECIMAL(18,6) NOT NULL DEFAULT 0;

ALTER TABLE usage_logs
  ADD COLUMN cost DECIMAL(18,6) NOT NULL DEFAULT 0;
