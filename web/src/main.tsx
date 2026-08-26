import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { router } from "./router";
import { applyTheme, readTheme } from "./lib/theme";
import "./index.css";

// Keep the class in sync when the OS flips while the tab is open and the user
// is on "system".
applyTheme(readTheme());
window
  .matchMedia("(prefers-color-scheme: dark)")
  .addEventListener("change", () => applyTheme(readTheme()));

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      // The dashboard is a live view of one small machine; refetching on focus
      // is cheap and keeps numbers honest without a websocket for everything.
      refetchOnWindowFocus: true,
      staleTime: 2_000,
      retry: (failureCount, err) => {
        // Never retry an auth failure into a loop — it just burns the rate
        // limiter and hides the sign-in screen.
        const status = (err as { status?: number })?.status;
        if (status === 401 || status === 403 || status === 404) return false;
        return failureCount < 2;
      },
    },
  },
});

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  </StrictMode>,
);
