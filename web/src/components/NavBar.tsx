"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";

const NAV_ITEMS = [
  { href: "/", label: "总览" },
  { href: "/agents", label: "Agent 库" },
  { href: "/tasks", label: "开工任务" },
] as const;

function isActive(pathname: string, href: string): boolean {
  if (href === "/") {
    return pathname === "/";
  }
  return pathname === href || pathname.startsWith(`${href}/`);
}

export default function NavBar() {
  const pathname = usePathname() ?? "/";
  return (
    <header className="nav">
      <div className="nav-inner">
        <Link href="/" className="brand" aria-label="智能体大脑协作平台 首页">
          <span className="brand-mark" aria-hidden="true">
            脑
          </span>
          <span className="brand-text">
            <span className="brand-name">智能体大脑协作平台</span>
            <span className="brand-sub">环境 / 会议先行模块</span>
          </span>
        </Link>
        <nav className="nav-links" aria-label="主导航">
          {NAV_ITEMS.map((item) => {
            const active = isActive(pathname, item.href);
            return (
              <Link
                key={item.href}
                href={item.href}
                className={`nav-link${active ? " active" : ""}`}
                aria-current={active ? "page" : undefined}
              >
                {item.label}
              </Link>
            );
          })}
        </nav>
      </div>
    </header>
  );
}
