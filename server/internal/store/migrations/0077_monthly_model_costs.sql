-- 按月累计的模型调用费用，用于网关的月度预算硬拦截（按 UTC 自然月）。
-- usage_logs.cost 仍是明细与报表口径；这张表只做按请求快速读取的累计值，RecordUsage 与明细同事务更新。
CREATE TABLE monthly_model_costs (
  month CHAR(7)     NOT NULL,
  cost  DECIMAL(18,6) NOT NULL DEFAULT 0,
  PRIMARY KEY (month)
);

-- 0071 之后已经产生的费用回填；升级前没有费用快照的行 cost=0，不影响。
INSERT INTO monthly_model_costs (month, cost)
SELECT DATE_FORMAT(created_at, '%Y-%m'), SUM(cost) FROM usage_logs GROUP BY DATE_FORMAT(created_at, '%Y-%m');
