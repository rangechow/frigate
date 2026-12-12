import {
  Ban, Bot, Check, Circle, CircleCheck, CircleDashed, CircleDot, CircleEllipsis,
  CircleOff, CirclePlay, CircleX, Clock3, Flag, Layers3, ListChecks, LoaderCircle,
  ScanEye, Timer, UserRound, UsersRound, type LucideIcon,
} from "lucide-react";
import { useState } from "react";
import { priorities } from "./data";

/** The same shape and color travel with a status across lists, boards and logs. */
const glyphs: Record<string, LucideIcon> = {
  backlog: CircleDashed, todo: Circle, in_progress: CirclePlay, in_review: ScanEye,
  done: CircleCheck, blocked: Ban, cancelled: CircleOff, running: LoaderCircle,
  completed: CircleCheck, failed: CircleX, queued: Clock3, dispatched: Timer,
  published: CircleCheck, unpublished: CircleDashed, has_draft: CircleEllipsis,
  archived: CircleOff, stopping: CircleOff, unknown: CircleDot,
};

export function StatusIcon({ tone, size = 15 }: {tone: string; size?: number}) {
  const Icon = glyphs[tone] ?? CircleDot;
  return <Icon size={size} className={`status-icon ${tone}`} strokeWidth={2.1} aria-hidden="true"/>;
}

export function Badge({ children, tone = "" }: {children:React.ReactNode; tone?:string}) {
  return <span className={`badge ${tone}`}>{glyphs[tone] && <StatusIcon tone={tone} size={13}/>}{children}</span>;
}

export function Priority({ value, compact=false }: {value: string; compact?:boolean}) {
  const label = priorities[value] ?? value;
  const bars = ["none", "low", "medium", "high"].indexOf(value);
  return <span className={`priority priority-${value}`} title={label}>
    {value==="urgent" ? <Flag size={15} fill="currentColor" aria-hidden="true"/> :
      <span className="signal" aria-hidden="true">{[1,2,3].map(n=>
        <i key={n} className={n<=bars?"lit":""}/>)}</span>}
    <span className={compact?"sr-only":""}>{label}</span>
  </span>;
}

function colorIndex(name: string) {
  let hash = 0;
  for (const char of name) hash = (Math.imul(hash,31)+char.charCodeAt(0)) >>> 0;
  return hash % 7;
}

type AvatarProps = {name:string;kind?:string;refUrl?:string;small?:boolean};

export function Avatar({name,kind="agent",refUrl,small}:AvatarProps){
  const [broken,setBroken]=useState("");
  const valid=refUrl && /^https?:\/\//.test(refUrl) && broken!==refUrl;
  const Icon=kind==="team"?UsersRound:kind==="agent"?Bot:UserRound;
  return <span title={name} aria-hidden="true"
    className={`avatar ${kind} ${small?"small":""} tint-${colorIndex(name)}`}>
    {valid?<img src={refUrl} onError={()=>setBroken(refUrl)} alt=""/>:<Icon size={small?14:19} strokeWidth={1.9}/>}
  </span>;
}

export function Assignee({name,kind,refUrl}:AvatarProps){
  return <span className="assignee" title={name}>
    {kind?<Avatar name={name} kind={kind} refUrl={refUrl} small/>:<span className="unassigned"><UserRound size={13}/></span>}
    <span>{name}</span>
  </span>;
}

export function WorkMark(){
  return <svg className="mark" viewBox="0 0 36 36" fill="none" aria-hidden="true">
    <path d="M3 23 18 4l-1 19z" fill="#9cdeff"/>
    <path d="M20 8 32 23H19z" fill="#ffc66d"/>
    <path d="M1 25h34l-7 7H8z" fill="#f5fbff"/>
    <path d="M8 32h20l3-3H5z" fill="#4d9ef3"/>
  </svg>;
}

// A compact nautical signature for the sidebar. Purely decorative.
export function Harbor(){
  return <svg aria-hidden="true" className="harbor" viewBox="0 0 240 160" fill="none">
    <defs>
      <linearGradient id="tide" x1="0" x2="0" y1="0" y2="1">
        <stop stopColor="#357cc2"/><stop offset="1" stopColor="#1b417c"/>
      </linearGradient>
      <linearGradient id="sun" x1="0" x2="0" y1="0" y2="1">
        <stop stopColor="#ffdd95"/><stop offset="1" stopColor="#f79060"/>
      </linearGradient>
      <radialGradient id="haze"><stop stopColor="#8ccfff" stopOpacity=".21"/><stop offset="1" stopColor="#8ccfff" stopOpacity="0"/></radialGradient>
    </defs>
    <ellipse cx="130" cy="87" rx="175" ry="79" fill="url(#haze)"/>
    <circle cx="166" cy="85" r="27" fill="url(#sun)"/>
    <path d="m0 73 24 11 21 1 14 8 13 1 11 9 41 1 29 1 50-16 37-8v44H0Z" fill="#3965a1"/>
    <path d="m240 61-17 7-12 10-18 3-22 16-17 6-42 6 128 4Z" fill="#27528c"/>
    <path d="m0 83 19 7 13-1 12 6 23 3 15 8H0Z" fill="#1d4274"/>
    <path d="M0 104h240v56H0z" fill="url(#tide)"/>
    <path d="M0 106h75m-28 7h53m-62 11h33m45-15h22m58 10h35m-64 22h50M10 139h60m43-4h34" stroke="#a5d7ff" strokeOpacity=".34" strokeLinecap="round"/>
    <path d="M138 106h47m-46 6h34m-21 5h30m-29 9h13m-7 6h12" stroke="#fbd191" strokeWidth="1.4" strokeLinecap="round" opacity=".75"/>
    <path d="M110 59v53" stroke="#152f59" strokeWidth="1.8"/>
    <path d="m111 59 13 4-13 3z" fill="#ff9b6e"/>
    <path d="M107 66 80 105h27Z" fill="#f2f8ff"/>
    <path d="m113 73 17 32h-17Z" fill="#82c9ff"/>
    <path d="M74 109h62l-10 8H85Z" fill="#10274e"/>
    <path d="M75 109h61" stroke="#ffb071" strokeWidth="2"/>
    <path d="M83 121h38m-25 6h18" stroke="#b2e0ff" opacity=".52" strokeLinecap="round"/>
    <path d="M0 119c27 0 51 17 91 18 64 1 113-23 149-9v32H0Z" fill="#204980" opacity=".7"/>
    <path d="M0 137c61-14 107 23 167 9 36-8 52-13 73-10v24H0Z" fill="var(--sidebar-sea)"/>
    <path d="M50 46q6-2 10 3 2-6 9-7m-33 17q4-1 7 3 2-5 6-5m135-18q4-1 7 3 2-4 7-4" stroke="#badbff" strokeWidth="1.3" strokeLinecap="round" opacity=".8"/>
  </svg>;
}

export function EmptyIcon({kind}:{kind?:"works"|"teams"|"agents"}){
  const Icon=kind==="teams"?UsersRound:kind==="agents"?Bot:kind==="works"?ListChecks:Layers3;
  return <span className="empty-icon"><Icon size={24}/><Check size={14}/></span>;
}
