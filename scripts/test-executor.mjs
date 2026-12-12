// Deterministic local integration fixture. Uses no model or remote machine.
import { createInterface } from "node:readline";

const messages = createInterface({ input: process.stdin, crlfDelay: Infinity });
const iterator = messages[Symbol.asyncIterator]();
const first = await iterator.next();
if (!first.done) {
  const input = JSON.parse(first.value);
  const output = (frame) => process.stdout.write(JSON.stringify(frame) + "\n");
  const action = (key, value) => output({ type: "action", action: { idempotency_key: key, ...value } });
  const requestAction = async (key, value) => {
    output({ type: "action", request_id: key, action: {idempotency_key: key, ...value} });
    const item = await iterator.next();
    if (item.done) throw new Error("No action receipt");
    const receipt = JSON.parse(item.value);
    if (receipt.type !== "action_result" || receipt.request_id !== key || !receipt.ok) {
      throw new Error("Action not accepted: " + JSON.stringify(receipt));
    }
    return receipt.result;
  };
  output({ type: "session", session_id: input.session_id || input.run_id });
  output({ type: "text", text: "Frigate integration fixture" });
  if (input.purpose === "work" && input.leader && !input.comments?.some((c) => c.content === "研究、文档与测试完成。")) {
    const member = input.team?.members.find((item) => item.agent_id !== input.agent_id);
    if (member) {
      action("status", { type: "update_work", work: { status: "in_progress" } });
      await requestAction("delegate", { type: "comment", comment: { content: "请调研、编写文档并给出测试结果。", mentions: [{type:"agent",id:member.agent_id}] } });
      action("decision", { type: "team_activity", outcome: "action", reason: "委派给成员" });
    }
  } else if (input.purpose === "work" && input.leader) {
    action("result", { type: "comment", comment: { content: "团队汇总：已完成调研、文档与测试。" } });
    action("review", { type: "update_work", work: { status: "in_review" } });
    action("decision", { type: "team_activity", outcome: "action", reason: "提交人工验收" });
  } else if (input.purpose === "work" && input.team) {
    action("reply", { type: "comment", comment: { content: "研究、文档与测试完成。" } });
    action("artifact", { type: "artifact", artifact: { kind: "report", name: "验证报告", content_or_ref: "测试通过" } });
  }
  output({ type: "completed", text: input.message ? `测试回复：${input.message}` : "执行完成。" });
  messages.close();
}
