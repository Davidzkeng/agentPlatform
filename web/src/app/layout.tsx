import type { Metadata } from "next";
import type { ReactNode } from "react";
import NavBar from "@/components/NavBar";
import "./globals.css";

export const metadata: Metadata = {
  title: "智能体大脑协作平台",
  description: "机器人大脑 · 环境与会议协作平台（环境 / 会议先行模块）",
};

export default function RootLayout({ children }: { children: ReactNode }) {
  return (
    <html lang="zh-CN">
      <body>
        <NavBar />
        <main className="app-main">{children}</main>
      </body>
    </html>
  );
}
