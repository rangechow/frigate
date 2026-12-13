// Offline v2 protocol fixture. No credentials, model or remote host are used.
import { createInterface } from "node:readline";
import { randomUUID } from "node:crypto";
const lines = createInterface({input: process.stdin})[Symbol.asyncIterator]();
const read = async () => {
  const {value,done}=await lines.next();
  if(done) process.exit(0);
  return JSON.parse(value);
};
const write = (frame) => process.stdout.write(JSON.stringify({v:2,...frame})+"\n");
const codex=!!process.env.FRIGATE_CODEX_BIN;
const capabilities=["session","resume","approval","question","actions","cancel"];
if(codex)capabilities.push("codex");
write({type:"ready",runtime_version:"2.0.0",capabilities});
const first=await read();
if(first.kind!=="cleanup"&&((first.plan.runtime.engine==="codex")!==codex||codex&&first.plan.runtime.profile))throw Error("Unexpected engine or profile");
if(first.type==="check"){
  const versions={runtime:"2.0.0"};
  if(codex)versions.codex="1.0.0";
  const failed=codex&&first.kind==="model"&&first.plan.runtime.model.id==="codex-failure";
  const result=failed?{ok:false,code:"codex_turn_failed",error:"private-fixture-error"}:{ok:true,result:{versions,capabilities}};
  write({type:"check_result",request_id:first.request_id,...result});
  process.stdin.destroy();
} else {
  const {plan,run_id,execution_instance}=first;
  if((plan.config.execution.engine==="codex")!==codex)throw Error("Agent and plan engines differ");
  if (first.v!==2 || first.type!=="execute" || plan.run_id!==run_id || plan.execution_instance!==execution_instance || process.env.FRIGATE_DATABASE_URL || process.env.FRIGATE_PASSWORD || process.env.FRIGATE_ADMIN_PASSWORD || !plan.runtime.model.base_url) throw Error("Invalid execution scope");
  let seq=0;
  const emit=(type,data={})=>write({type,run_id,execution_instance,seq:++seq,...data});
  const done=(type,data={})=>{emit(type,data);return lines.return()};
  const action=async (id,type,params)=>{
    emit("action",{request_id:id,action:{idempotency_key:id,type,...params}});
    const result=await read();
    if (!result.ok || result.request_id!==id) throw Error("Action failed");
    return result;
  };
  const go=async()=>{
    const {environment:e,session:s,work,leader,team,agent,message,task}=plan;
    const sid=s.id||randomUUID();
    emit("session",{session_id:sid,resumed:s.mode==="resume",environment_ref:e.ref,directory:e.directory,model:plan.runtime.model.id});
    emit("accepted",{message_id:randomUUID()});
    emit("started");
    if(message==="lost")return process.stdin.destroy();
    if(message==="hold"||message==="timeout"){
      const req=await read();
      if(req.type!=="cancel")throw Error("cancel expected");
      if(message==="timeout")return process.stdin.destroy();
      return done("cancelled");
    }
    if(message==="approve" || message==="question"){
      const id=randomUUID();
      const kind=message==="approve"?"approval":"question";
      const payload=kind==="approval"?{tool_name:"fixture_read",reason:"读取测试报告"}:{questions:[{id:"color",question:"选择颜色",options:[{label:"蓝色",value:"blue"},{label:"白色",value:"white"}]}]};
      emit("interaction",{request_id:id,interaction:{id,kind,payload}});
      const reply=await read();
      if(reply.type==="cancel")return done("cancelled");
      if(reply.request_id!==id||!reply.ok)throw Error("Invalid interaction reply");
      return done("completed",{text:reply.result.outcome||reply.result.answers[0].selected[0]});
    }
    if(message==="error")return done("failed",{code:"provider_auth_failed",error:"测试失败"});
    emit("text",{text:"Frigate v2"});
    if(work&&leader){
      if(task.triggers.some(t=>t.source==="member_reply")){
        await action("summary","comment",{comment:{content:"团队汇总：已完成调研、文档与测试。"}});
        await action("review","update_work",{work:{status:"in_review"}});
      }else{
        const member=team.members.find(m=>m.agent_id!==agent.id);
        if(member){
          await action("status","update_work",{work:{status:"in_progress"}});
          const delegate=()=>action("delegate","comment",{comment:{content:"请执行测试",mentions:[{type:"agent",id:member.agent_id}]}});
          const receipt=await delegate();
          if((await delegate()).operation_id!==receipt.operation_id) throw Error("Receipt not idempotent");
        }
      }
      await action("decision","team_activity",{outcome:"action",reason:"完成本轮协调"});
    }else if(work){
      await action("report","artifact",{artifact:{kind:"report",name:"测试报告",content_or_ref:"通过"}});
      await action("reply","comment",{comment:{content:"研究、文档与测试完成。"}});
    }
    return done("completed",{text:message||"执行完成。",session_id:sid});
  };
  await go();
}
