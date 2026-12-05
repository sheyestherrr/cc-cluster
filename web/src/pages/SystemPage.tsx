// 系统：数据目录、出口评估的开关、运行环境检查与操作记录。
// 卡片、键值格与数据表的样式取自 Resin（MIT）webui 的样式表，内容是本项目的。
import { CheckCircle2, Loader2, Pencil, RefreshCw, Stethoscope, Trash2, XCircle } from "lucide-react";
import { useCallback, useEffect, useState } from "react";
import { CommandLine } from "@/components/CopyButton";
import { Field, FormGrid, SwitchItem } from "@/components/Form";
import { ExportPanel } from "@/components/ExportPanel";
import { NotifyPanel } from "@/components/NotifyPanel";
import { PanelHead } from "@/components/PanelHead";
import { ServiceStatus } from "@/components/ServiceStatus";
import { ErrorBox, Page, PageHeader } from "@/components/PageHeader";
import { Button } from "@/components/ui/button";
import { Badge, Card } from "@/components/ui/card";
import { Dialog } from "@/components/ui/dialog";
import { Input, Select } from "@/components/ui/input";
import { useErrorToast, useToast } from "@/components/ui/toast";
import { api, errorText, type Check, type OldImages, type Op, type State } from "@/lib/api";
import { opDetail, opName } from "@/lib/ops";
import { isRunning } from "@/lib/slot-state";
import { bytesText, clockTime, cn, dateText, imageName } from "@/lib/utils";
import { SUB_TEST_HINT, subTestOptions } from "@/pages/PoolPage";

interface Props {
  state: State | null;
  loadError: string | null;
  refresh: () => Promise<void>;
}

/** 一项键值。wide 时独占一行；title 是悬停提示。 */
function KV({ k, v, title, wide }: { k: string; v?: string; title?: string; wide?: boolean }) {
  return (
    <div className={cn("kv", wide && "wide")} title={title}>
      <span>{k}</span>
      <strong className="mono">{v || "—"}</strong>
    </div>
  );
}


export function SystemPage({ state, loadError, refresh }: Props) {
  const [checks, setChecks] = useState<Check[] | null>(null);
  const [checking, setChecking] = useState(false);
  const [ops, setOps] = useState<Op[] | null>(null);
  const [error, setError] = useState("");
  // 操作记录读取不出来时原因留在页面上；修改设置失败以提示条显示。
  useErrorToast(ops ? error : "");
  const [images, setImages] = useState<{ gateway: string; worker: string } | null>(null);
  const [saving, setSaving] = useState(false);
  const [imagesError, setImagesError] = useState("");
  const [pruning, setPruning] = useState(false);
  const toast = useToast();

  const saveImages = async () => {
    if (!images) return;
    setSaving(true);
    setImagesError("");
    try {
      await api.setImages(images.gateway.trim(), images.worker.trim());
      await Promise.all([refresh(), loadOps()]);
      setImages(null);
      toast("镜像设置已更新，重建容器后生效");
    } catch (e) {
      // 失败时弹窗保持打开，已输入的引用不丢失。
      setImagesError(errorText(e));
    } finally {
      setSaving(false);
    }
  };

  const loadOps = useCallback(async () => {
    try {
      setOps(await api.ops());
    } catch (e) {
      setError(errorText(e));
    }
  }, []);
  useEffect(() => {
    void loadOps();
  }, [loadOps]);

  const setExitReport = async (auto: boolean) => {
    setError("");
    try {
      await api.setExitReportAuto(auto);
      await refresh();
    } catch (e) {
      setError(errorText(e));
    }
  };

  const setAutoCheck = async (auto: boolean) => {
    setError("");
    try {
      await api.setAutoCheck(auto);
      await refresh();
    } catch (e) {
      setError(errorText(e));
    }
  };

  const setSubTest = async (minutes: number) => {
    setError("");
    try {
      await api.setSubTestEvery(minutes);
      await refresh();
    } catch (e) {
      setError(errorText(e));
    }
  };

  const doctor = async () => {
    setChecking(true);
    setError("");
    try {
      setChecks(await api.doctor());
    } catch (e) {
      setError(errorText(e));
    } finally {
      setChecking(false);
    }
  };

  const failed = checks?.filter((c) => !c.ok).length ?? 0;

  return (
    <Page>
      <PageHeader title="系统" subtitle="集群信息、环境检查、通知与操作记录。" />
      {loadError && <ErrorBox text={loadError} />}
      {error && !ops && <ErrorBox text={error} />}

      <div className="grid items-stretch gap-3.5 min-[1400px]:grid-cols-2">
        <Card className="panel">
          <PanelHead title="集群" hint="版本、镜像与数据目录">
            <div className="flex flex-wrap justify-end gap-2">
              <Button variant="outline" size="sm" disabled={!state} onClick={() => state && (setImagesError(""), setImages({ gateway: state.cluster.gateway_image, worker: state.cluster.worker_image }))}>
                <Pencil />更换镜像
              </Button>
              <Button variant="outline" size="sm" onClick={() => setPruning(true)}>
                <Trash2 />清理旧版本镜像
              </Button>
            </div>
          </PanelHead>
          <div className="kv-grid two">
            <KV k="版本" v={state?.version} />
            <KV k="容器名前缀" v={state?.cluster.name} />
            <KV k="网关镜像" v={imageName(state?.cluster.gateway_image)} title={state?.cluster.gateway_image} />
            <KV k="worker 镜像" v={imageName(state?.cluster.worker_image)} title={state?.cluster.worker_image} />
            <KV k="数据目录" v={state?.data_dir} wide />
          </div>
          <SwitchItem
            label="启动槽位时查询出口评估"
            hint="经槽位的链路查询第三方接口，仅用于展示。"
            checked={state?.exit_report_auto ?? false}
            disabled={!state}
            onChange={setExitReport}
          />
          <SwitchItem
            label="槽位接线后自动自检"
            hint="在后台运行一次槽内自检，有未通过的项时在槽位卡片与总览上标出；仅在 cc-cluster web 或 cc-cluster watch 运行期间执行。"
            checked={state?.auto_check ?? false}
            disabled={!state}
            onChange={setAutoCheck}
          />
          {state && !state.watch && (
            <div className="subscription-switch-item !block space-y-2">
              <div className="flex items-start justify-between gap-3">
                <div className="min-w-0">
                  <div className="field-label">持续检测</div>
                  <p className="field-hint !mt-0.5">本网页界面以 --watch 0 运行，持续检测与自动自检都不进行。需要进行时依次执行：</p>
                </div>
                <Badge variant="warning">未进行</Badge>
              </div>
              {state.watch_commands?.map((c) => <CommandLine key={c} text={c} />)}
            </div>
          )}
          <div className="subscription-switch-item">
            <div className="min-w-0">
              <div className="field-label">定期测试订阅节点</div>
              <p className="field-hint !mt-0.5">{SUB_TEST_HINT}</p>
            </div>
            <Select aria-label="定期测试订阅节点" className="field-sm !w-auto" value={state?.sub_test_every_min ?? 60} disabled={!state} onChange={(e) => void setSubTest(Number(e.target.value))}>
              {subTestOptions(state?.sub_test_every_min ?? 60).map(([m, label]) => <option key={m} value={m}>{label}</option>)}
            </Select>
          </div>
          <ServiceStatus />
        </Card>

        <Card className="panel">
          <PanelHead title="运行环境" hint="检查 Docker、镜像与容器的网络能力">
            <Button variant="outline" size="sm" disabled={checking} onClick={doctor}>
              {checking ? <Loader2 className="spin" /> : <Stethoscope />}
              {checking ? "检查中…" : "运行检查"}
            </Button>
          </PanelHead>
          {!checks && <div className="empty-box plain"><p>{checking ? "检查中…" : "尚未检查。点击右上角的“运行检查”开始。"}</p></div>}
          {checks && (
            <>
              <div className={`callout ${failed ? "callout-error" : "callout-success"}`}>
                {failed ? <XCircle size={15} /> : <CheckCircle2 size={15} />}
                <span>{failed ? `${failed} 项未通过，共 ${checks.length} 项。` : `${checks.length} 项全部通过。`}</span>
              </div>
              <div className="flex flex-col gap-2">
                {checks.map((c) => (
                  <div key={c.name} className="snapshot-row !items-start">
                    {c.ok ? <CheckCircle2 size={16} className="mt-0.5 shrink-0 text-ok" /> : <XCircle size={16} className="mt-0.5 shrink-0 text-danger" />}
                    <div className="min-w-0 flex-1">
                      <p className="font-semibold">{c.name}</p>
                      <p className="break-words text-[12px] text-muted">{c.detail}</p>
                    </div>
                  </div>
                ))}
              </div>
            </>
          )}
        </Card>
      </div>

      <NotifyPanel onChanged={() => void loadOps()} />

      <ExportPanel running={(state?.slots ?? []).filter(isRunning).map((s) => s.id)} onDone={() => void loadOps()} />

      <Card className="panel">
        <PanelHead title="操作记录" hint="最近 40 条">
          <Button variant="outline" size="sm" onClick={loadOps}><RefreshCw />刷新</Button>
        </PanelHead>
        {ops === null && <div className="empty-box plain"><p>加载中…</p></div>}
        {ops?.length === 0 && <div className="empty-box plain"><p>暂无操作记录。</p></div>}
        {!!ops?.length && (
          <div className="data-table-wrap !mt-0">
            <table className="data-table compact">
              <thead>
                <tr>
                  <th>时间</th>
                  <th>操作</th>
                  <th>对象</th>
                  <th>结果</th>
                  <th>说明</th>
                </tr>
              </thead>
              <tbody>
                {ops.slice(0, 40).map((op, i) => (
                  <tr key={`${op.time}-${i}`}>
                    <td className="mono cell-sub whitespace-nowrap">{clockTime(op.time)}</td>
                    <td className="whitespace-nowrap" title={op.op}>{opName(op.op)}</td>
                    <td className="cell-main mono whitespace-nowrap">{op.target || "—"}</td>
                    <td><Badge variant={op.ok ? "success" : "danger"}>{op.ok ? "成功" : "失败"}</Badge></td>
                    <td className="cell-sub break-words">{op.ok ? opDetail(op.detail) : op.error}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Card>

      <Dialog
        open={!!images}
        onClose={() => setImages(null)}
        title="更换镜像"
        error={imagesError}
        busy={saving}
        form
        onSubmit={() => void saveImages()}
        description="仅修改镜像设置。运行中的容器仍使用原镜像，将网关停止后重新启动、槽位重建 worker 后生效。镜像需已拉取到本机。"
        className="mid"
        footer={
          <>
            <Button variant="outline" onClick={() => setImages(null)}>取消</Button>
            <Button type="submit" disabled={saving || !images?.gateway.trim() || !images?.worker.trim()}>{saving ? "保存中…" : "保存"}</Button>
          </>
        }
      >
        <FormGrid>
          <Field label="网关镜像" wide>
            <Input aria-label="网关镜像" spellCheck={false} value={images?.gateway ?? ""} onChange={(e) => images && setImages({ ...images, gateway: e.target.value })} />
          </Field>
          <Field label="worker 镜像" wide hint="新建槽位的默认镜像；已单独指定镜像的槽位不变。">
            <Input aria-label="worker 镜像" spellCheck={false} value={images?.worker ?? ""} onChange={(e) => images && setImages({ ...images, worker: e.target.value })} />
          </Field>
        </FormGrid>
      </Dialog>

      <PruneDialog open={pruning} onClose={() => setPruning(false)} onDone={() => void loadOps()} />

      <Card className="panel">
        <PanelHead title="致谢" hint="用到的开源项目" />
        <div className="text-[13px] leading-6 text-fg-2">
          <p>网页界面的版面、配色与样式取自 Resin（MIT 许可），分享链接的解析改写自该项目。</p>
          <p>构建配置与部分基础组件的行为沿用自 Claude-Hydra（MIT 许可）。</p>
          <p>网关核心是 Mihomo；默认 worker 镜像的软件包选择参考了 Claude Code 官方的开发容器。</p>
        </div>
      </Card>
    </Page>
  );
}

/** 清理旧版本镜像：打开时查找一次，确认后删除列出的镜像。 */
function PruneDialog({ open, onClose, onDone }: { open: boolean; onClose: () => void; onDone: () => void }) {
  const [found, setFound] = useState<OldImages | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const toast = useToast();

  useEffect(() => {
    if (!open) return;
    setFound(null);
    setError("");
    let live = true;
    api.oldImages().then(
      (r) => live && setFound(r),
      (e) => live && setError(errorText(e)),
    );
    return () => {
      live = false;
    };
  }, [open]);

  const images = found?.images ?? [];
  const prune = async () => {
    setBusy(true);
    setError("");
    try {
      const r = await api.pruneImages(images.map((i) => i.ref));
      onDone();
      onClose();
      toast(`已删除 ${r.data.removed.length} 个镜像`);
    } catch (e) {
      // 部分镜像未删除时重新查找，列表与实际一致。
      setError(errorText(e));
      onDone();
      api.oldImages().then(setFound, () => {});
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog
      open={open}
      onClose={onClose}
      title="清理旧版本镜像"
      error={error}
      busy={busy}
      description="删除本项目发布的、版本比当前设置旧的网关镜像与 worker 镜像。各槽位单独指定的镜像，以及本机任何容器（含已停止的）在用的镜像不在其中：运行中的网关与 worker 仍使用旧版本时，先将网关停止后重新启动、重建 worker。"
      className="mid"
      footer={
        <>
          <Button variant="outline" onClick={onClose}>取消</Button>
          <Button variant="destructive" disabled={busy || !images.length} onClick={() => void prune()}>
            {busy ? "删除中…" : images.length ? `删除 ${images.length} 个镜像` : "删除"}
          </Button>
        </>
      }
    >
      {!found && !error && <div className="empty-box plain"><p>查找中…</p></div>}
      {found?.notes.map((n) => <div key={n} className="callout callout-warning"><span>{n}</span></div>)}
      {found && !images.length && <div className="empty-box plain"><p>没有可删除的旧版本镜像。</p></div>}
      {!!images.length && (
        <>
          <div className="data-table-wrap !mt-0">
            <table className="data-table compact">
              <thead>
                <tr>
                  <th>镜像</th>
                  <th>大小</th>
                  <th>创建时间</th>
                </tr>
              </thead>
              <tbody>
                {images.map((i) => (
                  <tr key={i.ref}>
                    <td className="cell-main mono break-all">{i.ref}</td>
                    <td className="mono whitespace-nowrap">{bytesText(i.size)}</td>
                    <td className="mono cell-sub whitespace-nowrap">{dateText(i.created)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <p className="field-hint">大小含与其他镜像共享的层，实际释放的空间可能更少。同一台机器上另有数据目录、其网关已停止时，它使用的旧版本镜像也会被删除，再次启动前需重新拉取。</p>
        </>
      )}
    </Dialog>
  );
}
