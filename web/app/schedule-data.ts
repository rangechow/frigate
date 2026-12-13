"use client";

import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { api, APIError, Page, Preview, requestKey, Run, Status, useOperator, Work } from "./data";
import type { ScheduleRule } from "./schedule-time";
import type { WorkValues } from "./work-fields";

export type Schedule = {
  created_by?:string; updated_by?:string;
  id:string; name:string; state:string; revision:number; updated_at:string;
  action:"create_work"|"follow_up"; rule:ScheduleRule; overlap?:"skip_active"|"skip_unfinished";
  template?:Omit<WorkValues,"status">; work_id?:string; instruction?:string; next_fire_at?:string;
  reason?:string; last_occurrence?:Occurrence; assignee_id:string; assignee_type:string;
  consecutive_misses?:number; consecutive_failures?:number;
};

export type Occurrence = {
  id:string; schedule_id:string; kind:"occurrence"|"change"; revision:number; mode?:"auto"|"manual";
  scheduled_for_utc?:string; decided_at:string; outcome:string; reason?:string; work_id?:string; identifier?:string;
  run_id?:string; blocking_work_ids?:string[]; blocking_run_ids?:string[]; actor?:string; snapshot?:Schedule;
  work_status?:Status; run_status?:string; started_at?:string;run_reason?:string;missed_from?:string;timezone?:string;
};
export type ScheduleAccess = {can_manage:boolean;enabled:boolean};
export type ScheduleList = ScheduleAccess & Page<Schedule> & {
  control_revision:number;
  metrics?:Record<"active"|"due"|"oldest_delay_seconds"|"created"|"followed_up"|"skipped"|"failed"|"missed"|"queued",number>;
};
export type Blockers = {blockers?:Work[];blocking_runs?:Run[]};
export type ScheduleResult = ScheduleAccess & Blockers & {schedule:Schedule;work?:Work;occurrence?:Occurrence};
export type SchedulePreview = Preview & Blockers & {
  codex_subscription_required?:boolean;
  times:string[];week_count:number;first_work?:Work;instruction?:string;warnings?:string[];now:string;
};
export const scheduleStates:Record<string,string>={
  active:"已启用", paused:"已暂停", needs_attention:"需处理", finished:"已结束", archived:"已归档",
};
export const scheduleKind=(s:Schedule)=>s.action==="follow_up"?"定时跟进":s.rule.kind==="once"?"单次定时":"周期新建";
export const schedulePath="/work-schedules";

// Configuration and audit snapshots are role-specific. Discard them when leaving
// the page and never hydrate a different operator from the previous session.
export function useScheduleData<T>(path:string,enabled=true){
  const operator=useOperator();
  return useQuery({
    queryKey:["workspace","default",path,operator.data?.id,operator.data?.auth_version],
    enabled:enabled&&operator.isSuccess,queryFn:()=>api<T>(path),retry:false,gcTime:0,
  });
}

// Keep the exact body and idempotency key for a retry after an uncertain response.
// A fresh preview or a definitive refusal ends the current confirmation.
export function useScheduleRequest() {
  const client=useQueryClient();
  const [error,setError]=useState("");
  const [busy,setBusy]=useState(false);
  const [preview,setPreview]=useState<SchedulePreview>();
  const pending=useRef(false);
  const confirmation=useRef<{signature:string;key:string}|undefined>(undefined);
  function reset(){
    setPreview(undefined);
    confirmation.current=undefined;
    setError("");
  }
  function reject(e:unknown){
    if(e instanceof APIError&&(e.status===401||e.status===403||e.status===409)){
      void client.invalidateQueries({queryKey:["workspace","default"]});
    }
    setError((e as Error).message);
  }
  async function check(payload:()=>object) {
    if(pending.current)return;
    reset();
    pending.current=true;
    setBusy(true);
    try {
      const data=await api<SchedulePreview>(schedulePath+"/preview-trigger","POST",payload());
      setPreview(data);
    }catch(e){reject(e);}
    finally{pending.current=false;setBusy(false);}
  }
  async function commit<T=ScheduleResult>(path:string,method:string,body:object):Promise<T|undefined> {
    if(pending.current)return;
    const signature=JSON.stringify([path,method,body]);
    if(confirmation.current?.signature!==signature)confirmation.current={signature,key:requestKey()};
    pending.current=true;
    setBusy(true);setError("");
    try{
      const data=await api<T>(path,method,body,confirmation.current.key);
      reset();
      await client.invalidateQueries({queryKey:["workspace","default"]});
      return data;
    }catch(e){
      if(e instanceof APIError&&e.status<500){
        reset();
        reject(e);
      }else{
        setError("尚未收到确认，请重试同一操作核实结果。"+(e as Error).message);
      }
    }finally{pending.current=false;setBusy(false);}
  }
  return {error,busy,preview,check,commit,reset};
}
