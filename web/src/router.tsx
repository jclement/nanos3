import { createRootRoute, createRoute, createRouter } from "@tanstack/react-router";
import { Layout } from "./Layout";
import { Overview } from "./routes/Overview";
import { BucketPage } from "./routes/Bucket";
import { ObjectsPage } from "./routes/Objects";
import { ObjectPage } from "./routes/ObjectDetail";
import { LogsPage } from "./routes/Logs";
import { SettingsPage } from "./routes/Settings";
import { NotFound } from "./routes/NotFound";

const rootRoute = createRootRoute({ component: Layout, notFoundComponent: NotFound });

const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/",
  component: Overview,
});

const bucketRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/b/$bucket",
  component: BucketPage,
});

const objectsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/b/$bucket/objects",
  component: ObjectsPage,
  validateSearch: (s: Record<string, unknown>) => ({ prefix: (s.prefix as string) || "" }),
});

const objectRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/b/$bucket/object",
  component: ObjectPage,
  validateSearch: (s: Record<string, unknown>) => ({ key: (s.key as string) || "" }),
});

const logsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/logs",
  component: LogsPage,
  validateSearch: (s: Record<string, unknown>) => ({
    level: (s.level as string) || "info",
    q: (s.q as string) || "",
  }),
});

const settingsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/settings",
  component: SettingsPage,
});

const routeTree = rootRoute.addChildren([
  indexRoute,
  bucketRoute,
  objectsRoute,
  objectRoute,
  logsRoute,
  settingsRoute,
]);

// The app is mounted under /admin; the S3 API owns everything above it.
export const router = createRouter({ routeTree, basepath: "/admin" });

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}
