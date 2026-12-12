"use client";
import { useState } from "react";
import { Badge, Banner, Empty, Section, useSave } from "./components";
import { date, type Run, useData, usePage } from "./data";
import { ResolveExecution } from "./run";

type UnknownRun=Pick<Run,"id"|"purpose"|"created_at"|"execution_instance"|"cancellation_requested_at">;
type Cleanup={id:string;status:"pending"|"failed";attempts:number;next:string};
type Audit={actor:string;action:string;ref:string;revision:number;created_at:string};
type Counts={
  total:number;queued:number;dispatched:number;running:number;unknown:number;failed:number;completed:number;
  pending_approvals:number;pending_questions:number;workspace_waiting:number;environment_waiting:number;
  resume_attempts:number;resume_succeeded:number;average_startup_ms:number|null;startup_samples:number;
};
type Metrics=Counts & {as_of:string;by_protocol:Record<string,Counts>};

export function RuntimeMetrics(){
  const {data,error,isPending}=useData<Metrics>("/settings/metrics");
  const [filter,setFilter]=useState("");
  const values=filter?data?.by_protocol[filter]:data;
  return <Section title="执行概览" className="runtime-metrics" action={
    <select aria-label="指标协议" value={filter} onChange={e=>setFilter(e.target.value)}>
      <option value="">全部协议</option>
      {Object.keys(data?.by_protocol??{}).map(version=><option value={version} key={version}>{version}</option>)}
    </select>}>
    <Banner text={error?.message}/>
    {isPending&&<p className="muted">载入中…</p>}
    {values&&data&&<>
      <dl className="runtime-counters">
        <div><dt>排队</dt><dd>{values.queued}</dd></div>
        <div><dt>启动中</dt><dd>{values.dispatched}</dd></div>
        <div><dt>执行中</dt><dd>{values.running}</dd></div>
        <div><dt>待确认</dt><dd className={values.unknown?"danger":""}>{values.unknown}</dd></div>
      </dl>
      <div className="property"><span>待审批 / 回答</span>{values.pending_approvals} / {values.pending_questions}</div>
      <div className="property"><span>工作区等待</span>{values.workspace_waiting} 项</div>
      <div className="property"><span>环境额度等待</span>{values.environment_waiting} 项</div>
      <div className="property"><span>平均启动耗时</span>{values.average_startup_ms==null?"暂无样本":Math.round(values.average_startup_ms)+" ms · "+values.startup_samples+" 次"}</div>
      <div className="property"><span>会话恢复成功</span>{values.resume_attempts?values.resume_succeeded+" / "+values.resume_attempts:"暂无尝试"}</div>
      <div className="property"><span>完成 / 失败</span>{values.completed} / {values.failed}</div>
      <small>{date(data.as_of)} · 已保留 {values.total} 条记录</small>
    </>}
  </Section>;
}

export function UnconfirmedRuns(){
  const {data,error}=usePage<UnknownRun>("/settings/unknown-runs");
  return <Section title="待核对执行" count={data?.length}>
    <Banner text={error?.message}/>
    {!data?.length&&!error&&<p className="muted">{data?"暂无待核对执行":"载入中…"}</p>}
    {data?.map(item=><div key={item.id} className="item">
      <div className="row-line">
        <Badge tone="unknown">{item.purpose==="work"?"工作":"调试"}</Badge>
        <strong>{date(item.created_at)}</strong>
        {item.cancellation_requested_at&&<small>已请求停止</small>}
      </div>
      <p className="muted">Run · {item.id}</p>
      <p className="muted">执行实例 · {item.execution_instance}</p>
      <ResolveExecution run={item}/>
    </div>)}
  </Section>;
}

export function SessionCleanup(){
  const tasks=usePage<Cleanup>("/settings/session-cleanup");
  const log=usePage<Audit>("/settings/audit?limit=15");
  const {save,error,pending}=useSave();
  return <>
    <Section title="调试会话清理" count={tasks.data?.length}>
      <Banner text={error||tasks.error?.message}/>
      {!tasks.data?.length&&!tasks.error&&<p className="muted">{tasks.data?"暂无待清理会话":"载入中…"}</p>}
      {tasks.data?.map(job=><div key={job.id} className="item">
        <div className="row-line">
          <Badge tone={job.status==="failed"?"failed":"queued"}>{job.status==="failed"?"清理失败":"等待清理"}</Badge>
          <small>已尝试 {job.attempts} 次</small>
          {job.status==="failed"?
            <button disabled={pending} onClick={()=>void save("/settings/session-cleanup/"+encodeURIComponent(job.id)+"/retry","POST")}>重试清理</button>:
            <small>下次尝试 {date(job.next)}</small>}
        </div>
        <small>{job.id}</small>
      </div>)}
    </Section>
    <Section title="最近的管理操作">
      <Banner text={log.error?.message}/>
      {log.data?.length===0&&<Empty title="暂无管理记录"/>}
      {!!log.data?.length&&<details><summary>查看最近 {log.data.length} 项</summary>
        {log.data.map((entry,i)=><div key={i} className="item">
          <div className="row-line">
            <strong>{entry.actor}</strong><code>{entry.action}</code>
            <span className="grow">{entry.ref}</span>
            <small>r{entry.revision} · {date(entry.created_at)}</small>
          </div>
        </div>)}
      </details>}
    </Section>
  </>;
}
