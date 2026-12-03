export function StatePill({ state }: { state: string }) {
  const cls =
    state === "RUNNING" || state === "ACTIVE" || state === "COMPLETED" || state === "HEALTHY"
      ? "ok"
      : state === "STOPPED" || state === "FAILED" || state === "UNHEALTHY" || state === "ROLLED_BACK"
        ? "bad"
        : state === "PROVISIONING" || state === "PENDING" || state === "ACTIVATING" || state === "IN_PROGRESS"
          ? "warn"
          : "";
  return <span className={`pill ${cls}`}>{state}</span>;
}

export function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="stat">
      <span className="k">{label}</span>
      <span className="v" style={{ fontSize: 14 }}>{children}</span>
    </div>
  );
}
