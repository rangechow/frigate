import type { Metadata } from "next";
import "./styles.css";

export const metadata: Metadata = {
  title: "Frigate",
  description: "Agent、Team 和 Work 的协作工作台",
};

export default function Layout({ children }: { children: React.ReactNode }) {
  return <html lang="zh-CN"><body>{children}</body></html>;
}
