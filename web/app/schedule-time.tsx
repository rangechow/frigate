"use client";

import { Field } from "./components";

export type ScheduleRule = {
  kind:"once"|"cron";
  timezone:string;
  at?:string;
  expression?:string;
  start_date?:string;
  end_date?:string;
};

const presets = {
  quarter:"每 15 分钟", half:"每 30 分钟", hourly:"每小时", daily:"每天",
  weekdays:"周一至周五", weekly:"每周", monthly:"每月", custom:"自定义 Cron",
};
type Preset = keyof typeof presets;
export type Timing = {
  timezone:string;
  local:string;
  offset:string;
  preset:Preset;
  expression:string;
  time:string;
  days:number[];
  monthDay:string;
  start:string;
  end:string;
};
const validDays = ["周日","周一","周二","周三","周四","周五","周六"];
const pad=(n:number)=>String(n).padStart(2,"0");

// Convert an absolute instant to civil time in the plan's zone, never the browser's.
function localParts(ms:number, timezone:string) {
  const parts = new Intl.DateTimeFormat("en-GB", {
    timeZone:timezone, year:"numeric", month:"2-digit", day:"2-digit",
    hour:"2-digit", minute:"2-digit", hourCycle:"h23", timeZoneName:"longOffset",
  }).formatToParts(ms);
  const read=(type:string)=>parts.find(p=>p.type===type)?.value;
  const date=read("year")+"-"+read("month")+"-"+read("day");
  const time=read("hour")+":"+read("minute");
  const offset=read("timeZoneName")?.slice(3)||"+00:00";
  return {local:date+"T"+time,date,time,offset};
}

export function scheduleTime(iso:string|undefined, timezone:string, seconds=false){
  if(!iso)return "—";
  const ms=Date.parse(iso);
  if(!Number.isFinite(ms))return "—";
  try{
    const {date,time,offset}=localParts(ms,timezone);
    return date+" "+time+(seconds?":"+pad(new Date(ms).getUTCSeconds()):"")+" UTC"+offset;
  }catch{return iso;}
}

// A missing hour has no valid offset. A repeated hour has two. Let the user choose.
function offsets(local:string, zone:string) {
  if(!local||!zone)return [];
  try{
    const ms=Date.parse(local+"Z");
    const candidates=[-1,0,1].map(day=>localParts(ms+day*86400000,zone).offset);
    return [...new Set(candidates)].filter(o=>localParts(Date.parse(local+o),zone).local===local);
  }catch{return [];}
}

export function initialTiming(rule?:ScheduleRule):Timing {
  const timezone=rule?.timezone||Intl.DateTimeFormat().resolvedOptions().timeZone||"UTC";
  const ms=rule?.at?Date.parse(rule.at):Date.now()+3600000;
  // The server's timezone database may be newer than the browser's.
  let local;
  try{local=localParts(ms,timezone);}
  catch{local={local:"",offset:""};}
  const expression=rule?.expression?.trim()||"0 9 * * 1-5";
  const [m,h,d,month,weekday]=expression.split(/\s+/);
  let preset:Preset="custom";
  if(expression==="*/15 * * * *")preset="quarter";
  else if(expression==="*/30 * * * *")preset="half";
  else if(month==="*"&&/^\d+$/.test(m)){
    if(h==="*"&&d==="*"&&weekday==="*")preset="hourly";
    else if(/^\d+$/.test(h)){
      if(d==="*"){
        if(weekday==="*")preset="daily";
        else if(weekday==="1-5")preset="weekdays";
        else if(/^[0-6](,[0-6])*$/.test(weekday))preset="weekly";
      }else if(weekday==="*"&&/^\d+$/.test(d))preset="monthly";
    }
  }
  return {
    timezone,local:local.local,offset:rule?.at?local.offset:"",preset,expression,
    time:preset==="custom"||preset==="quarter"||preset==="half"?"09:00":pad(h==="*"?9:Number(h))+":"+pad(Number(m)),
    days:preset==="weekly"?weekday.split(",").map(Number):[1],
    monthDay:preset==="monthly"?d:"1",start:rule?.start_date||"",end:rule?.end_date||"",
  };
}

function cron(t:Timing) {
  const [hour,minute]=t.time.split(":").map(Number);
  switch(t.preset){
  case "quarter":return "*/15 * * * *";
  case "half":return "*/30 * * * *";
  case "hourly":return minute+" * * * *";
  case "daily":return minute+" "+hour+" * * *";
  case "weekdays":return minute+" "+hour+" * * 1-5";
  case "weekly":return minute+" "+hour+" * * "+t.days.join(",");
  case "monthly":return minute+" "+hour+" "+t.monthDay+" * *";
  case "custom":return t.expression.trim();
  }
}

export function makeRule(t:Timing, kind:ScheduleRule["kind"]):ScheduleRule {
  const timezone=t.timezone.trim();
  if(kind==="once"){
    const candidates=offsets(t.local,timezone);
    if(!candidates.length)throw new Error("请核对时区和日期，所选时区中不存在这个时刻。");
    const offset=candidates.length===1?candidates[0]:t.offset;
    if(!candidates.includes(offset))throw new Error("该时刻出现两次，请选择 UTC 偏移。");
    return {kind,timezone,at:t.local+":00"+offset};
  }
  if(t.preset==="weekly"&&!t.days.length)throw new Error("请至少选择一周中的一天。");
  return {kind,timezone,expression:cron(t),start_date:t.start||undefined,end_date:t.end||undefined};
}

export function ruleLabel(rule:ScheduleRule){
  if(rule.kind==="once")return scheduleTime(rule.at,rule.timezone);
  const t=initialTiming(rule);
  switch(t.preset){
  case "weekly":return t.days.map(d=>validDays[d]).join("、")+" "+t.time;
  case "monthly":return "每月 "+t.monthDay+" 日 "+t.time;
  case "daily":case "weekdays":return presets[t.preset]+" "+t.time;
  case "hourly":return "每小时 "+t.time.slice(3)+" 分";
  case "custom":return t.expression;
  default:return presets[t.preset];
  }
}

export function TimingFields({value:t,kind,follow,change}:{
  value:Timing; kind:ScheduleRule["kind"]; follow:boolean; change:(v:Partial<Timing>)=>void;
}){
  const repeated=kind==="once"?offsets(t.local,t.timezone.trim()):[];
  const zones=Intl.supportedValuesOf?.("timeZone")??[];
  return <>
    <Field label="时区">
      <input list="schedule-zones" value={t.timezone} required placeholder="Asia/Shanghai" onChange={e=>change({timezone:e.target.value,offset:""})}/>
      <datalist id="schedule-zones">{["UTC",...zones].map(z=><option key={z} value={z}/>)}</datalist>
    </Field>
    {kind==="once"?<>
      <Field label="派发时间"><input type="datetime-local" required value={t.local} onChange={e=>change({local:e.target.value,offset:""})}/></Field>
      {repeated.length>1&&<Field label="时钟回拨时，此时刻出现两次。请选择 UTC 偏移">
        <select required value={t.offset} onChange={e=>change({offset:e.target.value})}>
          <option value="">选择偏移</option>{repeated.map(o=><option key={o} value={o}>UTC{o}</option>)}
        </select>
      </Field>}
      <small>按所选时区派发。服务中断时最多补发 1 小时内的预约。</small>
    </>:<>
      <Field label="重复频率"><select value={t.preset} onChange={e=>{
        const preset=e.target.value as Preset;
        change({preset,expression:preset==="custom"?cron(t):t.expression});
      }}>
        {Object.entries(presets).map(([key,label])=><option key={key} value={key}>{label}</option>)}
      </select></Field>
      {t.preset==="weekly"&&<div className="schedule-days" role="group" aria-label="重复日期">
        {[1,2,3,4,5,6,0].map(d=><button key={d} type="button" aria-pressed={t.days.includes(d)}
          onClick={()=>change({days:t.days.includes(d)?t.days.filter(n=>n!==d):[...t.days,d].sort()})}>{validDays[d]}</button>)}
      </div>}
      {t.preset==="monthly"&&<Field label="每月几日"><input type="number" min={1} max={31} required value={t.monthDay} onChange={e=>change({monthDay:e.target.value})}/><small>没有指定日期的月份会跳过。</small></Field>}
      {t.preset==="hourly"?<Field label="每小时的第几分钟">
        <select value={t.time.slice(3)} onChange={e=>change({time:"09:"+e.target.value})}>{Array.from({length:60},(_,i)=><option key={i}>{pad(i)}</option>)}</select>
      </Field>:t.preset==="custom"?<Field label="Cron 表达式">
        <input required value={t.expression} onChange={e=>change({expression:e.target.value})}/>
        <small>分、时、日、月、星期。最短间隔 15 分钟，日与星期仅可限制其中一项。</small>
      </Field>:!["quarter","half"].includes(t.preset)&&<Field label="派发时刻"><input type="time" required value={t.time} onChange={e=>change({time:e.target.value})}/></Field>}
      <div className="two">
        <Field label="开始日期（可选）"><input type="date" value={t.start} onChange={e=>change({start:e.target.value})}/></Field>
        <Field label={follow?"结束日期（必填）":"结束日期（可选）"}><input type="date" min={t.start||undefined} required={follow} value={t.end} onChange={e=>change({end:e.target.value})}/></Field>
      </div>
      <small>含起止日，周一至周五不考虑调休。中断后只补最近 5 分钟内的最后一期。</small>
    </>}
  </>;
}
