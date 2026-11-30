// 提示条：页面顶部居中，从上方落下，停留一段时间后淡出；新的在最上方，旧的依次下移。
// 外观用 Resin（MIT）的 toast-container / toast-item。操作的结果（成功、失败、警告）都用它显示；
// 反映当前状态的说明（无法连接 Docker、页面加载失败等）留在页面上，输入框的格式说明留在输入框下方。
// 界面上称“提示”，与发往外部渠道的“通知”（components/NotifyPanel.tsx）区分。
//
// 容器是 popover="manual"，显示时位于浏览器的顶层：模态对话框打开时新来的提示条也在对话框之上。
// 模态对话框以外的内容不可操作，这时提示条看得到，但不能悬停暂停或关闭，只能等它淡出。
import { AlertCircle, AlertTriangle, CheckCircle2, X } from "lucide-react";
import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { cn } from "@/lib/utils";

export type ToastKind = "success" | "error" | "warning";

export interface ToastOptions {
  /** 附带的命令输出，默认收起。 */
  log?: string[];
  /** 同一来源的新提示条替换旧的（例如同一个对话框再次提交失败），不叠加。 */
  key?: string;
}

type Push = (text: string, kind?: ToastKind, opt?: ToastOptions) => void;

interface Toast {
  id: number;
  kind: ToastKind;
  text: string;
  log: string[];
  key?: string;
  leaving: boolean;
}

/** 同时显示的提示条数；再多时最早的一条先移除。 */
const MAX = 4;
/** 与 toast-out 动画的时长一致。 */
const LEAVE_MS = 340;

const Ctx = createContext<Push>(() => {});

export function useToast() {
  return useContext(Ctx);
}

/** error 变为非空时以失败的提示条显示；key 相同的旧提示条被替换。用于各处“操作失败的原因”。 */
export function useErrorToast(error: string | undefined, key?: string) {
  const push = useToast();
  useEffect(() => {
    if (error) push(error, "error", { key });
  }, [error, key, push]);
}

/** 停留时间随字数增加：成功的 3 至 5 秒，失败与警告的 6 至 15 秒；每个字 80 毫秒。 */
function lifetime(text: string, kind: ToastKind): number {
  const t = 1500 + text.length * 80;
  return kind === "success" ? Math.min(5000, Math.max(3000, t)) : Math.min(15_000, Math.max(6000, t));
}

const canPopover = typeof HTMLElement !== "undefined" && "popover" in HTMLElement.prototype;

/** 读屏软件的播报：支持 ariaNotify 时用它（模态对话框打开时也能播报），否则由容器的 aria-live 播报。 */
const notifier = typeof document !== "undefined" ? (document as Document & { ariaNotify?: (text: string) => void }).ariaNotify : undefined;

const reducedMotion = () => typeof window !== "undefined" && window.matchMedia("(prefers-reduced-motion: reduce)").matches;

let seq = 0;

/** 当前的提示条容器；对话框打开后调用 raiseToasts，把正在显示的提示条放回对话框之上。 */
let container: HTMLDivElement | null = null;

/** 把正在显示的提示条重新放到顶层的最上面：模态对话框打开后调用，否则对话框的遮罩会盖住已有的提示条。 */
export function raiseToasts() {
  if (!canPopover || !container?.matches(":popover-open")) return;
  container.hidePopover();
  container.showPopover();
}

const ICONS = { success: CheckCircle2, error: AlertCircle, warning: AlertTriangle };

export function ToastProvider({ children }: { children: ReactNode }) {
  const [items, setItems] = useState<Toast[]>([]);
  const timers = useRef(new Map<number, ReturnType<typeof setTimeout>>());
  const box = useRef<HTMLDivElement>(null);
  const shownTop = useRef(0);

  const remove = useCallback((id: number) => {
    clearTimeout(timers.current.get(id));
    timers.current.delete(id);
    setItems((v) => v.filter((t) => t.id !== id));
  }, []);
  // 先播放淡出，再从列表中移除。
  const dismiss = useCallback(
    (id: number) => {
      clearTimeout(timers.current.get(id));
      setItems((v) => v.map((t) => (t.id === id ? { ...t, leaving: true } : t)));
      timers.current.set(id, setTimeout(() => remove(id), reducedMotion() ? 0 : LEAVE_MS));
    },
    [remove],
  );
  const arm = useCallback((t: Toast) => {
    clearTimeout(timers.current.get(t.id));
    timers.current.set(t.id, setTimeout(() => dismiss(t.id), lifetime(t.text, t.kind)));
  }, [dismiss]);
  // 指针停在提示条上或焦点在其中时不计时，离开后重新计时：较长的句子可以读完。
  const hold = (t: Toast) => !t.leaving && clearTimeout(timers.current.get(t.id));
  const resume = (t: Toast) => !t.leaving && arm(t);

  const push = useCallback<Push>(
    (text, kind = "success", opt = {}) => {
      const t: Toast = { id: ++seq, kind, text, log: opt.log ?? [], key: opt.key, leaving: false };
      setItems((v) => [t, ...v.filter((o) => !opt.key || o.key !== opt.key)].slice(0, MAX));
      arm(t);
      notifier?.call(document, text);
    },
    [arm],
  );

  useLayoutEffect(() => {
    const el = box.current;
    if (!el) return;
    container = el;
    if (canPopover) {
      if (!items.length) {
        if (el.matches(":popover-open")) el.hidePopover();
        shownTop.current = 0;
      } else if (items[0].id !== shownTop.current) {
        // 来了新的提示条：模态对话框打开着时重新放到顶层的最上面，回到对话框之上。
        shownTop.current = items[0].id;
        if (!el.matches(":popover-open")) el.showPopover();
        else if (document.querySelector("dialog:modal")) raiseToasts();
      }
    }
    // 超出窗口底部时先移除最早的一条（在最下方）。
    const last = el.lastElementChild;
    if (items.length > 1 && last && last.getBoundingClientRect().bottom > window.innerHeight - 12) remove(items[items.length - 1].id);
  }, [items, remove]);

  return (
    <Ctx.Provider value={push}>
      {children}
      <div
        ref={box}
        {...(canPopover ? { popover: "manual" } : {})}
        className="toast-container"
        role="region"
        aria-label="提示"
        aria-live={notifier ? undefined : "polite"}
      >
        {items.map((t) => {
          const Icon = ICONS[t.kind];
          return (
            <div
              key={t.id}
              className={cn("toast-item", `toast-${t.kind}`, t.leaving && "toast-exit")}
              onPointerEnter={() => hold(t)}
              onPointerLeave={() => resume(t)}
              onFocus={() => hold(t)}
              onBlur={(e) => !e.currentTarget.contains(e.relatedTarget) && resume(t)}
            >
              <Icon size={16} className="toast-icon" />
              <div className="toast-body">
                <p className="toast-text">{t.text}</p>
                {t.log.length > 0 && (
                  <details className="toast-log">
                    <summary>命令输出（{t.log.length} 行）</summary>
                    <pre>{t.log.join("\n")}</pre>
                  </details>
                )}
              </div>
              <button
                type="button"
                className="toast-close"
                aria-label="关闭提示"
                onClick={(e) => {
                  // 关闭的提示条里有焦点时，焦点移到相邻一条的关闭按钮；没有其他提示条则移出提示区。
                  const item = e.currentTarget.closest(".toast-item");
                  const next = (item?.nextElementSibling ?? item?.previousElementSibling)?.querySelector<HTMLButtonElement>(".toast-close");
                  if (next) next.focus();
                  else e.currentTarget.blur();
                  dismiss(t.id);
                }}
              >
                <X size={14} />
              </button>
            </div>
          );
        })}
      </div>
    </Ctx.Provider>
  );
}
