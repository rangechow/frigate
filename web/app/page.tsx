"use client";

import { QueryClient, QueryClientProvider, useQueryClient } from "@tanstack/react-query";
import {
  Bot, ChevronRight, ClipboardList, PanelLeftClose, PanelLeftOpen,
  Settings2, UsersRound, WifiOff,
} from "lucide-react";
import { useEffect, useState } from "react";
import { Agents } from "./agents";
import { Teams } from "./teams";
import { Works } from "./works";
import { Settings, settingsTabs } from "./settings";
import { Agent, bindIdentity, FilterContext, Team, useAccess, useOperator, usePage, useRealtime, Work } from "./data";
import { Banner, Spin } from "./components";
import { AccountControl, SetupPage } from "./people";
import { Avatar, Harbor, StatusIcon, WorkMark } from "./visuals";

const nav = [
  { key: "works", label: "Works", icon: ClipboardList },
  { key: "agents", label: "Agents", icon: Bot },
  { key: "teams", label: "Teams", icon: UsersRound },
] as const;

function App() {
  const connected = useRealtime();
  const {readOnly,operator}=useAccess();
  const [path,setPath] = useState(()=>location.hash.replace(/^#\/?/,"")||"works");
  const [compact,setCompact] = useState(false);
  const [scope,id,mode,tail] = path.split("/");
  const current = scope==="settings"?{label:"Settings"}:nav.find(item=>item.key===scope) ?? nav[0];
  const works = usePage<Work>("/works?");
  const agents = usePage<Agent>("/agents?archived=true");
  const teams = usePage<Team>("/teams?archived=true");
  const activeTeams = teams.data?.filter(t=>!t.archived);
  const counts = {
    works: works.data?.length,
    agents: agents.data?.filter(a=>!a.archived).length,
    teams: activeTeams?.length,
  };
  const selected = scope==="works"&&id==="schedules"?"定时任务":
    scope==="settings" ? settingsTabs(operator).find(t=>t.key===id &&
      (operator?.can_manage||operator?.mode==="legacy"||!["people","credentials"].includes(id)))?.label :
    scope==="agents" ? agents.data?.find(a=>a.id===id)?.identity.name :
    scope==="teams" ? teams.data?.find(t=>t.id===id)?.name :
    works.data?.find(w=>w.id===id || w.identifier===id)?.identifier;
  const leaf = scope==="agents"&&mode==="draft"?"查看草稿":
    scope==="agents"&&mode?.match(/^v\d+$/)?mode:
    scope==="works"&&id==="schedules"?(tail==="edit"?"编辑":tail==="copy"?"复制":mode?"计划详情":undefined):
    mode==="follow-up"?"定时跟进":mode==="template"||mode==="scheduled"?"新建定时任务":
    id==="new" ? "新建" : mode==="edit" ? (readOnly?"查看":"编辑") : mode==="webhook" ? "Webhook" : undefined;

  useEffect(()=>{
    setCompact(localStorage.getItem("frigate-compact-nav")==="true");
    const route=()=>{
      setPath(location.hash.replace(/^#\/?/,"")||"works");
      window.scrollTo(0,0);
    };
    route();
    window.addEventListener("hashchange",route);
    return ()=>window.removeEventListener("hashchange",route);
  },[]);

  function go(next:string) {
    location.hash="/"+next;
    setPath(next);
  }

  return <div className={`shell${compact?" is-compact":""}`}>
    <aside className="sidebar">
      <a className="brand" href="#/works" aria-label="Frigate"><WorkMark/><span>Frigate</span></a>
      <nav aria-label="主导航">
        {nav.map(({key,label,icon:Icon})=>
          <a href={`#/${key}`} key={key} aria-label={label} title={label} aria-current={scope===key?"page":undefined}>
            <Icon size={18}/><span>{label}</span>
            {counts[key]!=null&&<small>{counts[key]}</small>}
          </a>)}
      </nav>
      <div className="side-shortcuts">
        {!!works.data?.length&&<section>
          <h2>最近工作</h2>
          {works.data.slice(0,5).map(w=><a href={`#/works/${w.id}`} key={w.id}
            title={`${w.identifier} · ${w.title}`} aria-current={scope==="works"&&id===w.id?"page":undefined}>
            <StatusIcon tone={w.status} size={15}/><span>{w.title}</span>
          </a>)}
        </section>}
        {!!activeTeams?.length&&<section>
          <h2>团队</h2>
          {activeTeams.slice(0,5).map(t=><a href={`#/teams/${t.id}`} key={t.id}
            title={t.name} aria-current={scope==="teams"&&id===t.id?"page":undefined}>
            <Avatar kind="team" name={t.name} refUrl={t.avatar_ref} small/><span>{t.name}</span>
          </a>)}
        </section>}
      </div>
      <nav aria-label="工作台设置" className="settings-nav">
        <a href="#/settings" title="Settings" aria-label="Settings" aria-current={scope==="settings"?"page":undefined}>
          <Settings2 size={18}/><span>Settings</span>
        </a>
      </nav>
      <Harbor/>
    </aside>
    <main>
      <div className="topline">
        <button type="button" className="icon-button nav-toggle" aria-label={compact?"展开侧栏":"收起侧栏"}
          title={compact?"展开侧栏":"收起侧栏"} onClick={()=>{
            setCompact(!compact);
            localStorage.setItem("frigate-compact-nav",String(!compact));
          }}>{compact?<PanelLeftOpen size={17}/>:<PanelLeftClose size={17}/>}</button>
        <div className="crumbs" aria-label="当前位置">
          <span>工作台</span><ChevronRight/>
          {id?<a href={`#/${scope}`}>{current.label}</a>:<strong>{current.label}</strong>}
          {selected&&<><ChevronRight/><strong>{selected}</strong></>}
          {leaf&&<><ChevronRight/><strong>{leaf}</strong></>}
        </div>
        <div className={`sync ${connected?"online":"offline"}`} role="status">
          {connected?<i/>:<WifiOff size={14}/>}
          {connected?"实时同步":"正在重连"}
        </div>
        <AccountControl/>
      </div>
      <div className="content">
        {scope==="settings"?<Settings page={id} harness={mode}/>:scope==="agents"?<Agents id={id} mode={mode} go={go}/>:scope==="teams"?<Teams id={id} mode={mode} go={go}/>:<Works id={id} mode={mode} tail={tail} go={go}/>}
      </div>
    </main>
  </div>;
}
function AuthenticatedApp(){
  const identity=useOperator(true);
  const me=identity.data;
  const [bound,setBound]=useState<string>();
  const key=me && JSON.stringify([me.id,me.source,me.role,me.mode,me.auth_version]);
  const client=useQueryClient();
  useEffect(()=>{
    if(key && me && !bound){bindIdentity(me.auth_version);setBound(key);}
    else if(key && key!==bound)window.dispatchEvent(new Event("frigate-auth-changed"));
  },[key,bound,me]);
  useEffect(()=>{
    const check=()=>void client.invalidateQueries({queryKey:["workspace","default","/me"]});
    window.addEventListener("frigate-auth-check",check);
    return ()=>window.removeEventListener("frigate-auth-check",check);
  },[client]);
  if(identity.isError)return <section className="panel login-panel"><h2>无法确认访问权限</h2>
    <Banner text={identity.error.message}/><button onClick={()=>void identity.refetch()}>重试</button></section>;
  if(!me||!bound||bound!==key)return <Spin/>;
  if(me.mode==="setup")return <SetupPage operator={me}/>;
  return <App/>;
}
const newClient=()=>new QueryClient({defaultOptions:{queries:{staleTime:1500,refetchOnWindowFocus:true}}});
export default function Home(){
  const [session,setSession]=useState(()=>({client:newClient(),epoch:0}));
  const [filters]=useState(()=>new Map<string,unknown>());
  useEffect(()=>{
    const reset=()=>{
      bindIdentity();
      session.client.clear();
      setSession({client:newClient(),epoch:session.epoch+1});
    };
    const clear=()=>filters.clear();
    const restore=(e:PageTransitionEvent)=>{if(e.persisted)reset();};
    const channel="BroadcastChannel" in window?new BroadcastChannel("frigate-auth"):null;
    if(channel)channel.onmessage=reset;
    window.addEventListener("frigate-auth-changed",reset);
    window.addEventListener("hashchange",clear);
    window.addEventListener("pageshow",restore);
    return ()=>{
      channel?.close();
      window.removeEventListener("frigate-auth-changed",reset);
      window.removeEventListener("hashchange",clear);
      window.removeEventListener("pageshow",restore);
    };
  },[session,filters]);
  return <FilterContext.Provider value={filters}>
    <QueryClientProvider key={session.epoch} client={session.client}><AuthenticatedApp/></QueryClientProvider>
  </FilterContext.Provider>;
}
