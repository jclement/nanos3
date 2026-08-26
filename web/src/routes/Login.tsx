import { useState } from "react";
import { post, ApiError } from "../lib/api";
import { Banner, Button, Input, Panel } from "../components/ui";

export function Login({ onSignedIn }: { onSignedIn: () => void }) {
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await post("/session", { password });
      onSignedIn();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Could not sign in");
      setPassword("");
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="mx-auto flex min-h-full w-full max-w-sm flex-col justify-center px-4 py-16">
      <div className="mb-5 flex items-center justify-center gap-2">
        <span className="h-2.5 w-2.5 rounded-full bg-accent" />
        <h1 className="text-lg font-semibold text-heading">nanos3</h1>
      </div>
      <Panel>
        {error && <Banner kind="error">{error}</Banner>}
        <form onSubmit={submit}>
          <label className="mb-3 block">
            <span className="mb-1 block text-xs font-medium text-heading">Admin password</span>
            <Input
              type="password"
              value={password}
              autoFocus
              autoComplete="current-password"
              onChange={(e) => setPassword(e.target.value)}
            />
          </label>
          <Button type="submit" variant="primary" disabled={busy || !password} className="w-full justify-center">
            {busy ? "Signing in…" : "Sign in"}
          </Button>
        </form>
      </Panel>
      <p className="mt-4 text-center text-xs text-muted">
        Printed once at first run. Recover it with <code className="font-mono">--show-password</code>.
      </p>
    </div>
  );
}
