// 面板的标题行：标题与说明在左，操作按钮在右。
import type React from "react";

export function PanelHead({ title, hint, children }: { title: string; hint: string; children?: React.ReactNode }) {
  return (
    <div className="panel-head">
      <div>
        <h3>{title}</h3>
        <p>{hint}</p>
      </div>
      {children}
    </div>
  );
}
