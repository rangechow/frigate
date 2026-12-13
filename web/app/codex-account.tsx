"use client";
import { useCallback, useEffect, useRef, useState } from "react";
import { ExternalLink, LogIn, LogOut, RefreshCw, X } from "lucide-react";
import { Badge, Banner, Section } from "./components";
import { api, APIError, date } from "./data";

type WindowLimit={remaining_percent:number;window_minutes?:number;resets_at?:number};
type Limits={id:string;primary?:WindowLimit;secondary?:WindowLimit};
type Account={
  status:"signed_out"|"pending"|"signed_in"|"failed";
  email?:string;plan_type?:string;limits?:Limits[];limits_unavailable?:boolean;message?:string;
};
type Action="account"|"login"|"logout"|"cancel";
const errors={
  account:"无法获取 ChatGPT 账号状态，请稍后刷新。",
  login:"未能发起登录，请刷新账号状态后重试。",
  cancel:"未确认登录是否已取消，请刷新账号状态。",
  logout:"未确认是否已退出 ChatGPT，请刷新账号状态。",
};

function authorizationLink(value?:string){
  if(!value)return "";
  try{
    const url=new URL(value);
    if(url.protocol!=="https:"||url.username||url.password||url.port||url.hash||
      !["auth.openai.com","chatgpt.com","auth0.openai.com"].includes(url.hostname))return "";
    if(["access_token","refresh_token","id_token","code","client_secret"].some(k=>url.searchParams.has(k)))return "";
    return url.href;
  }catch{}
  return "";
}

function period(minutes:number|undefined,fallback:string){
  if(!minutes||minutes<0)return fallback;
  if(minutes%1440===0)return minutes/1440+" 天";
  if(minutes%60===0)return minutes/60+" 小时";
  return minutes+" 分钟";
}

function Usage({limits}:{limits:Limits[]}){
  return <div className="codex-limits">{limits.flatMap(({id,primary,secondary})=>
    [primary,secondary].map((row,i)=>{
      if(!row||!Number.isFinite(row.remaining_percent))return null;
      const remaining=Math.max(0,Math.min(100,row.remaining_percent));
      const label=[id&&id!=="codex"?id:"",period(row.window_minutes,i?"次额度":"主额度")].filter(Boolean).join(" · ");
      const reset=row.resets_at?new Date(row.resets_at*1000):null;
      return <div key={id+"-"+i}>
        <div className="row-line"><strong className="grow">{label}</strong>
          <span>剩余 {Number(remaining.toFixed(1))}%</span>
        </div>
        <progress value={remaining} max={100} aria-label={label+"剩余额度"}/>
        {reset&&Number.isFinite(reset.getTime())&&<small>{date(reset.toISOString())} 重置</small>}
      </div>;
    })
  )}</div>;
}

// Keep the one-time URL and account details out of workspace queries, saved
// filters and navigation state. The owner is the current Frigate identity.
export function CodexAccount({onSignedIn}:{onSignedIn:(ready:boolean)=>void}){
  const [account,setAccount]=useState<Account>();
  const [link,setLink]=useState("");
  const [busy,setBusy]=useState<Action>();
  const [error,setError]=useState("");
  const generation=useRef(0);
  const request=useCallback(async (action:Action,poll=false)=>{
    const current=++generation.current;
    if(!poll)setBusy(action);
    if(action!=="account")setLink("");
    setError("");
    try{
      const {auth_url,...next}=await api<Account&{auth_url?:string}>("/settings/codex/"+action,action==="account"?"GET":"POST");
      if(current!==generation.current)return;
      if(!["signed_in","signed_out","pending","failed"].includes(next.status))throw new Error();
      setAccount(next);
      onSignedIn(next.status==="signed_in");
      if(next.status!=="pending")setLink("");
      else if(action==="login"){
        const url=authorizationLink(auth_url);
        setLink(url);
        if(!url)setError("授权链接无效，请取消登录后重试。");
      }
    }catch(e){
      if(current!==generation.current)return;
      if(e instanceof APIError&&[401,403].includes(e.status)){
        setAccount(undefined);setLink("");onSignedIn(false);
      }
      const code=e instanceof APIError?e.code:"";
      setError(code==="login_pending"?"已有登录正在进行，请稍后刷新。":
        code==="account_busy"?"个人订阅有待执行或正在运行的任务或检查，请等待结束后再切换账号。":
        code==="already_signed_in"?"已登录 ChatGPT，请刷新账号状态。":
        code==="codex_account_unavailable"?"无法访问 Codex 账号，请核对 CLI、私有目录和网络。":errors[action]);
    }finally{
      if(current===generation.current)setBusy(undefined);
    }
  },[onSignedIn]);
  useEffect(()=>{
    void request("account");
    return ()=>{generation.current++;onSignedIn(false);};
  },[request,onSignedIn]);
  useEffect(()=>{
    if(busy||error||account?.status!=="pending")return;
    const timer=setTimeout(()=>void request("account",true),2500);
    return ()=>clearTimeout(timer);
  },[account,busy,error,request]);
  const waiting=account?.status==="pending";
  const connected=account?.status==="signed_in";
  const hasLimits=account?.limits?.some(l=>l.primary||l.secondary);
  return <Section title="个人 ChatGPT 账号" className="codex-account" action={
    <button type="button" onClick={()=>void request("account")} disabled={!!busy}><RefreshCw size={14}/>{busy==="account"?"刷新中…":"刷新账号与额度"}</button>
  }>
    <div className="row-line">
      {connected?<><Badge tone="published">已登录</Badge>
        {account.email&&<strong>{account.email}</strong>}
        {account.plan_type&&<span>订阅 · {account.plan_type}</span>}
      </>:waiting?<Badge tone="running">等待授权</Badge>:
        account?<Badge tone={account.status==="failed"?"failed":"unpublished"}>{account.status==="failed"?"登录失败":"未登录"}</Badge>:!error&&<small>正在读取账号状态…</small>}
      <span className="grow"/>
      {connected?<button type="button" disabled={!!busy} onClick={()=>{
        if(window.confirm("退出当前 ChatGPT 账号？个人订阅模型下次执行前需要重新登录。"))void request("logout");
      }}><LogOut size={14}/>{busy==="logout"?"退出中…":"退出 ChatGPT"}</button>:
        waiting?<button type="button" disabled={!!busy} onClick={()=>void request("cancel")}><X size={14}/>{busy==="cancel"?"取消中…":"取消登录"}</button>:
          account&&<button type="button" className="primary" disabled={!!busy} onClick={()=>void request("login")}>
            <LogIn size={14}/>{busy==="login"?"正在发起登录…":"登录 ChatGPT"}
          </button>}
    </div>
    <Banner text={error||(account?.status==="failed"&&(account.message||"登录未完成，请重试。"))||undefined}/>
    {waiting?<div className="codex-authorization">
      {link?<><a href={link} target="_blank" rel="noopener noreferrer" referrerPolicy="no-referrer" className="inline-link">
        在新标签页授权 ChatGPT <ExternalLink size={14}/></a>
        <p className="muted">请在运行 Frigate 的电脑上打开授权页。远程部署需先转发本机回调端口。授权完成后这里会自动更新。</p></>:
        !error&&<p className="muted">授权链接只在发起登录的页面显示。请在原页面完成授权，或取消后重新登录。</p>}
    </div>:connected?<>{hasLimits&&<Usage limits={account.limits!}/>}
      {(account.limits_unavailable||!hasLimits)&&<p className="muted">暂未获取到完整额度，可稍后刷新。</p>}
    </>:account&&<p className="muted">登录后可使用个人订阅运行 Codex。账号仅供本人使用，API Key 模型可独立使用。</p>}
  </Section>;
}
