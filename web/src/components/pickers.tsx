/** 可搜索的下拉选择与日期选择：对外接口不变，由 kou_UI 的 KouSelect / KouDatePicker 实现。 */
import { useTranslation } from "react-i18next";
import { KouDatePicker, KouSelect } from "@kou-ui/react";
import { cn } from "@/lib/utils";

export interface ComboOption {
  value: string;
  label: string;
  /** 第二行灰字，例如部门、代码。也参与搜索。 */
  hint?: string;
  /** 分组名：显示在选项右侧，也参与搜索；同组的选项挨在一起。 */
  group?: string;
}

/**
 * 可搜索的单选下拉。value 为空字符串表示未选；allowEmpty 时列表顶部有一项「emptyLabel」。
 */
export function Combobox({
  value,
  onChange,
  options,
  placeholder,
  emptyLabel,
  allowEmpty = false,
  id,
  className,
  "aria-label": ariaLabel,
}: {
  value: string;
  onChange: (v: string) => void;
  options: ComboOption[];
  placeholder?: string;
  /** allowEmpty 时「不选」那一项的文字。 */
  emptyLabel?: string;
  allowEmpty?: boolean;
  id?: string;
  className?: string;
  "aria-label"?: string;
}) {
  const { t } = useTranslation();
  const groups = [...new Set(options.map((o) => o.group ?? ""))];
  const sorted = groups.length > 1 ? groups.flatMap((g) => options.filter((o) => (o.group ?? "") === g)) : options;
  const items = [
    ...(allowEmpty ? [{ value: "", label: emptyLabel ?? t("pickers.none") }] : []),
    ...sorted.map((o) => ({ value: o.value, label: o.label, note: o.hint, hint: o.group })),
  ];
  return (
    <KouSelect
      id={id}
      aria-label={ariaLabel}
      className={cn("w-full", className)}
      options={items}
      value={value}
      onChange={onChange}
      placeholder={placeholder ?? t("pickers.choose")}
      searchable
    />
  );
}

const pad = (n: number) => String(n).padStart(2, "0");
/** Date → 本地日期 "YYYY-MM-DD"。 */
const toYmd = (d: Date) => `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;

/**
 * 日期选择。value / onChange 用本地日期字符串 "YYYY-MM-DD"，空字符串表示未选（弹层里可以清除）。
 * futureOnly 时不能选今天之前的日期（过期时间这类字段）。
 */
export function DatePicker({
  value,
  onChange,
  placeholder,
  futureOnly = false,
  "aria-label": ariaLabel,
}: {
  value: string;
  onChange: (v: string) => void;
  placeholder?: string;
  futureOnly?: boolean;
  "aria-label"?: string;
}) {
  const { t } = useTranslation();
  return (
    <KouDatePicker
      value={value}
      onChange={onChange}
      placeholder={placeholder ?? t("pickers.pickDate")}
      min={futureOnly ? toYmd(new Date()) : undefined}
      aria-label={ariaLabel}
    />
  );
}
