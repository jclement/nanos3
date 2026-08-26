import { useEffect, useState } from "react";
import { Link, Outlet, useRouterState } from "@tanstack/react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Monitor, Moon, ScrollText, Settings2, Sun, LayoutGrid, LogOut } from "lucide-react";
import { get, del } from "./lib/api";
import { applyTheme, nextTheme, readTheme, type Theme } from "./lib/theme";
import { Login } from "./routes/Login";
import { Button } from "./components/ui";

type Session = { authenticated: boolean; passwordFixed: boolean };
type Health = { status: string; version: string; update_available: boolean };

function ThemeToggle() {
  const [theme, setTheme] = useState<Theme>(readTheme);
  const Icon = theme === "system" ? Monitor : theme === "light" ? Sun : Moon;
  return (
    <button
      onClick={() => {
        const t = nextTheme(theme);
        setTheme(t);
        applyTheme(t);
      }}
      title={`Theme: ${theme}`}
      className="rounded p-1.5 text-header-fg/70 hover:bg-white/10 hover:text-header-fg"
    >
      <Icon className="h-4 w-4" />
    </button>
  );
}

function NavTab({ to, icon, children }: { to: string; icon: React.ReactNode; children: React.ReactNode }) {
  const path = useRouterState({ select: (s) => s.location.pathname });
  const active = to === "/" ? path === "/" : path.startsWith(to);
  return (
    <Link
      to={to}
      className={`flex items-center gap-1.5 rounded px-2 py-1 text-xs transition-colors ${
        active
          ? "bg-white/15 text-header-fg"
          : "text-header-fg/60 hover:bg-white/10 hover:text-header-fg"
      }`}
    >
      {icon}
      <span className="hidden sm:inline">{children}</span>
    </Link>
  );
}

export function Layout() {
  const qc = useQueryClient();
  const session = useQuery({
    queryKey: ["session"],
    queryFn: () => get<Session>("/session"),
  });
  const health = useQuery({ queryKey: ["health"], queryFn: () => get<Health>("/health") });

  // A 401 from any query means the session lapsed; drop back to the sign-in
  // screen rather than leaving half-loaded pages behind.
  useEffect(() => {
    const unsub = qc.getQueryCache().subscribe((e) => {
      const err = e.query.state.error as { status?: number } | null;
      if (err?.status === 401) qc.setQueryData(["session"], { authenticated: false });
    });
    return unsub;
  }, [qc]);

  if (session.isLoading) {
    return <div className="p-8 text-sm text-muted">Loading…</div>;
  }
  if (!session.data?.authenticated) {
    return <Login onSignedIn={() => qc.invalidateQueries()} />;
  }

  return (
    <div className="flex min-h-full flex-col">
      <header className="sticky top-0 z-30 flex h-10 shrink-0 items-center gap-2 bg-header px-3 text-header-fg">
        <Link to="/" className="flex items-center gap-2 text-sm font-semibold">
          <span className="h-2 w-2 rounded-full bg-accent" />
          nanos3
        </Link>
        <nav className="ml-3 flex items-center gap-1">
          <NavTab to="/" icon={<LayoutGrid className="h-3.5 w-3.5" />}>
            Buckets
          </NavTab>
          <NavTab to="/logs" icon={<ScrollText className="h-3.5 w-3.5" />}>
            Logs
          </NavTab>
          <NavTab to="/settings" icon={<Settings2 className="h-3.5 w-3.5" />}>
            Settings
          </NavTab>
        </nav>
        <div className="ml-auto flex items-center gap-1">
          <ThemeToggle />
          <Button
            size="sm"
            variant="ghost"
            className="text-header-fg/70 hover:bg-white/10 hover:text-header-fg"
            onClick={async () => {
              await del("/session");
              qc.setQueryData(["session"], { authenticated: false });
            }}
          >
            <LogOut className="h-3.5 w-3.5" />
            <span className="hidden sm:inline">Sign out</span>
          </Button>
        </div>
      </header>

      <main className="mx-auto w-full max-w-6xl flex-1 px-3 py-4 md:px-5">
        <Outlet />
      </main>

      <footer className="mx-auto w-full max-w-6xl px-3 pb-6 text-xs text-muted md:px-5">
        © {new Date().getFullYear()} Jeff Clement ·{" "}
        {health.data ? (health.data.version === "dev" ? "DEV" : `v${health.data.version}`) : "…"}
      </footer>
    </div>
  );
}
