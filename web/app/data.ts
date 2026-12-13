"use client";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { createContext, useContext, useEffect, useState } from "react";

export type Identity = { name: string; description: string; avatar_ref?: string; tags?: string[] };
export type Engine = "dsh"|"codex";
export type ModelAuth = "api_key"|"chatgpt";
export const engineName=(engine?:Engine)=>engine==="codex"?"Codex":"DSH";
export type Role = "viewer"|"developer"|"admin";
export type Operator = {
  id:string; scope:string; admin:boolean; can_manage:boolean; can_approve:boolean; can_resolve:boolean; login_enabled:boolean; protocol?:number;
  codex_enabled?:boolean;
  mode:"open"|"managed"|"setup"|"legacy"; role:Role; name:string; username:string; logged_in:boolean;
  source:"local"|"gateway"|"guest"|"open"|"legacy"; auth_version:string; access_revision:number;
  can_write:boolean; can_automate:boolean; can_control:boolean; initialized:boolean;
  setup_method:"password"|"code"|"gateway";
};
export const canUseChatGPT=(me?:Operator)=>me?.protocol===2&&!!me.codex_enabled&&me.mode==="managed"&&me.logged_in&&me.can_manage&&me.role==="admin";
export type OptionsSchema = Record<string,{type:"string"|"boolean"|"array"|"string[]";enum?:string[]}>;
export type ResourceBinding = { ref: string; version?: string; options?: Record<string, unknown> };
export type Spec = {
  identity: Identity; instructions: string; model: ResourceBinding; skills?: ResourceBinding[];
  mcp?: ResourceBinding[]; knowledge?: ResourceBinding[]; memory: ResourceBinding;
  execution: { engine?: Engine; profile?: string; target?: string; directory?: string; timeout_seconds?: number; concurrency?: number };
};
type Attribution = { created_by?:string; updated_by?:string };
export type Agent = Attribution & { id: string; identity: Identity; release_status: string; version_no?: number; active_runs: number; revision: number; archived: boolean; published_version_id?: string };
export type Draft = { spec: Spec; revision: number; based_on_version_id?: string };
export type Version = { id: string; spec: Spec; version_no: number; published_at: string; published_by?:string };
export type Member = { agent_id: string; role_description: string };
export type Team = Attribution & { id: string; name: string; description: string; instructions: string; avatar_ref?: string; leader_agent_id: string; members: Member[]; archived: boolean; revision: number };
export type Reference = { kind: string; name: string; content_or_ref: string };
export type Artifact = Reference & { id: string; created_at: string };
export type Binding = { id: string; team_snapshot?: Team; versions?: Record<string, string>; version_numbers?: Record<string, number> };
export type WebhookTemplate = {title:string;description:string;acceptance_criteria:string;priority:string};
export type WebhookInput = WebhookTemplate & {
  team_id:string;receipt_id:string;received_at:string;keywords:string[];encoding:string;body:string;
};
export type ScheduleOrigin = {
  schedule_id:string; name:string; occurrence_id:string; mode:string; timezone:string;
  action:string; revision:number; scheduled_for_utc:string; dispatched_at:string;
};
export type FollowUp = {id:string;name:string;revision:number;state:string;work_id:string;next_fire_at?:string;timezone:string};
export type Work = Attribution & {
  environment_ref?:string; directory?:string;
  webhook?: WebhookInput;
  schedule?: ScheduleOrigin;
  follow_up?: FollowUp;
  id: string; identifier: string; title: string; description: string; acceptance_criteria: string; status: Status;
  priority: string; assignee_type: string; assignee_id: string; parent_work_id?: string; inputs?: Reference[];
  owner_binding_id?: string; revision: number; archived: boolean; updated_at: string; result_comment_id?: string;
};
export type Trigger = {type:string; source?:string; content?:string; comment_id?:string; revision?:number;source_run_id?:string};
export type Selection = {
  runtime:{engine?:Engine;profile?:string;model:{ref:string;id:string;provider?:string;version?:string;auth_mode?:ModelAuth};timeout_seconds?:number};
  environment:{ref:string;directory:string;access:string;kind:string;source:string;revision?:number};
  resource_versions?:Record<string,string>;
};
export type Question = {
  id:string; question?:string; header?:string; text?:string;prompt?:string; detail?:string;
  multiSelect?:boolean;intent?:{kind:string;approve?:string;reject?:string;always?:string};
  options?:{value?:string;label:string;description?:string}[];
  allowMultiple?:boolean;allow_multiple?:boolean;allowCustom?:boolean;allow_custom?:boolean;
};
export type Interaction = {
  id:string; kind:"approval"|"question"; status:"pending"|"answered"|"expired"|"cancelled";
  expires_at:string;decided_by?:string;decided_at?:string;
  payload:{tool_name?:string;call_id?:string;reason?:string;questions?:Question[];arguments?:unknown;target?:string;environment_ref?:string};
};
export type RetryPreview = {
  agent_id:string;version_no?:number;environment_ref?:string;directory?:string;has_snapshot:boolean;
  operations?:{id:string;type:string;object_id:string}[];warning?:string;
};
export type Run = {
  actor_name?:string;can_retry?:boolean;
  schedule?: ScheduleOrigin;
  id: string; status: string; purpose: string; work_id?: string; agent_id: string; version_no?: number; trigger_type: string;
  retry_of_run_id?: string; error?: string; result?: string; debug_message?: string; cancellation_requested_at?: string;
  execution_observation?: string; execution_instance?: string; created_at: string; config_snapshot: Spec;
  principal_id?:string;permission_scope?:string;protocol?:number;launcher_ref?:string;accepted_at?:string;started_at?:string;runtime_message_id?:string;environment_fingerprint?:string;
  transcript_cleared_at?:string;
  plan_snapshot?:Selection & {session?:{mode:string;reason?:string};task?:{triggers?:Trigger[]}};
  actual?:{resumed:boolean;session_id:string;model:string;environment_ref:string;directory:string};
  interactions?:Interaction[];triggers?:Trigger[];wait_reason?:string;resolved_by?:string;failure_reason?:string;
};
export type Comment = { id: string; mentions?: {id:string;type:string}[]; author_type: string; author_id?: string; author_name?:string; can_edit?:boolean; parent_comment_id?: string; deleted?: boolean; content: string; comment_type: string; created_at: string; revision: number };
export type Activity = { id: string; type: string; detail: string; created_at: string; actor_name?:string };
export type Debug = { id: string; draft_revision: number; spec_snapshot: Spec; closed: boolean; created_at: string; plan_snapshot?:Selection };
export type Resource = {
  kind:string; ref:string; version?:string; name:string; status?:string; access?:"read"|"write";
  default_directory?:string; default?:boolean; options_schema?:OptionsSchema; engine?:Engine|""; codex_supported?:boolean; auth_mode?:ModelAuth;
};
export type TargetScope = {agent_id?:string;agent_name?:string;reason?:string;engine?:Engine;environment_ref?:string;directory?:string;access?:string;model_ref?:string;environment_source?:string};
export type Target = TargetScope & {version_no?:number;source?:string;outcome:string;context_ref?:string;members?:TargetScope[]};
export type Preview = { targets: Target[]; preview_revision: string; follow_ups?: FollowUp[] };
export type EventLine = { sequence: number; type: string; payload: unknown; created_at: string };
export type Page<T> = { items: T[]; next_cursor?: string };
export const states = {
  backlog:"待整理", todo:"待办", in_progress:"进行中", in_review:"待验收", done:"已完成", blocked:"已阻塞", cancelled:"已取消",
} as const;
export type Status = keyof typeof states;
export const priorities: Record<string, string> = { none:"无优先级", low:"低", medium:"中", high:"高", urgent:"紧急" };
export const bindingTypes: Record<string,string> = { agent:"Agent", team:"Team" };
export const live = (r: Pick<Run,"status">) => ["queued","dispatched","running"].includes(r.status);
export const date = (s?: string) => s ? new Intl.DateTimeFormat("zh-CN",{month:"short",day:"numeric",hour:"2-digit",minute:"2-digit"}).format(new Date(s)) : "—";
export const emptySpec = (): Spec => ({identity:{name:"",description:""},instructions:"",model:{ref:""},memory:{ref:""},execution:{}});
export function query(params: Record<string, string | undefined>) {
  return new URLSearchParams(Object.entries(params).flatMap(([k,v])=>v ? [[k,v]]:[])).toString();
}
export class APIError extends Error {
  constructor(message:string, readonly status:number, readonly code?:string){super(message);}
}
export const requestKey=()=>globalThis.crypto?.randomUUID?.() ?? `${Date.now()}-${Math.random()}`;
// Bind writes to the identity under which this tab loaded its data. A stale
// tab must never silently perform an operation as the newly signed-in user.
let authVersion:string|undefined;
let epoch=0;
export function bindIdentity(version?:string){
  authVersion=version;
  if(version===undefined)epoch++;
}
export function refreshIdentity(){
  if("BroadcastChannel" in window){
    const channel=new BroadcastChannel("frigate-auth");
    channel.postMessage("changed");channel.close();
  }
  window.dispatchEvent(new Event("frigate-auth-changed"));
}
export async function api<T>(path: string, method = "GET", body?: unknown, idempotencyKey?:string): Promise<T> {
  const requestEpoch=epoch;
  const headers: Record<string,string> = {};
  if (method !== "GET") {
    if(authVersion===undefined)throw new APIError("正在更新登录身份，请稍后重试",409);
    headers["X-Frigate-Authorization-Version"]=authVersion;
    headers["Content-Type"]="application/json";
    headers["Idempotency-Key"]=idempotencyKey??requestKey();
  }
  const r=await fetch("/api"+path,{method,headers,cache:"no-store",redirect:"error",body:method==="GET"?undefined:JSON.stringify(body??{})});
  if (!r.ok) {
    const data=await r.json().catch(()=>null);
    if(path!=="/me" && [401,403,409].includes(r.status))window.dispatchEvent(new Event("frigate-auth-check"));
    const detail=Array.isArray(data?.details) ? `（${data.details.join("、")}）` : "";
    throw new APIError((data?.message ?? `请求失败 (${r.status})`)+detail,r.status,data?.code);
  }
  const data=r.status===204?true:await r.json();
  if(requestEpoch!==epoch)throw new APIError("已忽略上一登录会话的响应",409);
  // React Query can notify a nested observer before the root gate. Never
  // publish a different identity into an existing session's query cache.
  if(path==="/me"&&authVersion!==undefined&&data.auth_version!==authVersion){
    window.dispatchEvent(new Event("frigate-auth-changed"));
    throw new APIError("正在重新确认访问权限",409);
  }
  return data as T;
}
export function useOperator(poll=false) {
  return useQuery({queryKey:["workspace","default","/me"],queryFn:()=>api<Operator>("/me"),
    retry:false,refetchInterval:poll?30000:false,refetchOnWindowFocus:poll?"always":false});
}
export function useAccess(){
  const operator=useOperator().data;
  return {operator,readOnly:!operator?.can_write,canAutomate:!!operator?.can_automate,canControl:!!operator?.can_control};
}
// Only non-sensitive list filters survive identity changes on the current
// route. Query data, editors and private sessions get a new React tree.
export const FilterContext=createContext<Map<string,unknown>|null>(null);
export function useFilterState<T>(key:string,initialValue:T){
  const filters=useContext(FilterContext);
  const routeKey=(typeof window==="undefined"?"":location.hash)+"|"+key;
  const [value,setValue]=useState<T>(()=>filters?.has(routeKey)?filters.get(routeKey) as T:initialValue);
  useEffect(()=>{filters?.set(routeKey,value);},[filters,routeKey,value]);
  return [value,setValue] as const;
}
export function useData<T>(path: string, enabled = true) {
  return useQuery({queryKey:["workspace","default",path],queryFn:()=>api<T>(path),enabled,retry:false});
}
export function usePage<T>(path: string, enabled = true) {
  return useQuery({queryKey:["workspace","default",path],enabled,retry:false,queryFn:async()=>{
    let cursor="";
    const items:T[]=[];
    do {
      const suffix=cursor ? `${path.includes("?")?"&":"?"}cursor=${encodeURIComponent(cursor)}` : "";
      const value:Page<T>=await api<Page<T>>(path+suffix);
      items.push(...value.items??[]);
      cursor=value.next_cursor??"";
    } while(cursor);
    return items;
  }});
}
export function useRealtime() {
  const [connected,setConnected]=useState(false);
  const client=useQueryClient();
  useEffect(()=>{
    let ws:WebSocket|undefined; let timer:ReturnType<typeof setTimeout>|undefined; let disposed=false;
    let refresh:ReturnType<typeof setTimeout>|undefined;
    const scheduleRefresh=(urgent=false)=>{
      if(disposed||refresh&&!urgent)return;
      if(urgent)clearTimeout(refresh);
      refresh=setTimeout(async ()=>{
        refresh=undefined;
        await client.invalidateQueries({queryKey:["workspace","default","/me"]});
        const me=client.getQueryData<Operator>(["workspace","default","/me"]);
        if(!disposed && me && me.auth_version===authVersion)
          void client.invalidateQueries({queryKey:["workspace","default"],predicate:q=>q.queryKey[2]!=="/me"});
      },urgent?0:200);
    };
    const reconnect=()=>{
      const scheme=location.protocol==="https:"?"wss:":"ws:";
      let authChanged=false;
      ws=new WebSocket(scheme+"//"+location.host+"/ws");
      ws.onopen=()=>{setConnected(true);scheduleRefresh();};
      ws.onmessage=event=>{
        try{authChanged=JSON.parse(event.data)?.type==="auth:changed";}catch{/* A plain notification also triggers a refresh. */}
        scheduleRefresh(authChanged);
      };
      ws.onclose=()=>{
        if(disposed)return;
        setConnected(false);
        if(!authChanged)scheduleRefresh();
        timer=setTimeout(reconnect,authChanged?100:1800);
      };
    };
    reconnect();
    return()=>{disposed=true;clearTimeout(timer);clearTimeout(refresh);ws?.close();};
  },[client]);
  return connected;
}
