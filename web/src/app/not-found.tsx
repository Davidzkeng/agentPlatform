import Link from "next/link";

export default function NotFound() {
  return (
    <div className="container">
      <div className="not-found">
        <h1>404</h1>
        <p className="page-subtitle">页面不存在或已删除。</p>
        <div className="row mt-16" style={{ justifyContent: "center" }}>
          <Link href="/" className="btn btn-primary">
            返回总览
          </Link>
          <Link href="/agents" className="btn btn-secondary">
            Agent 库
          </Link>
        </div>
      </div>
    </div>
  );
}
