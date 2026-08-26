import { Link } from "@tanstack/react-router";
import { Button, Panel } from "../components/ui";

export function NotFound() {
  return (
    <Panel className="mx-auto mt-12 max-w-md text-center">
      <div className="mb-2 text-3xl">🪣</div>
      <h1 className="mb-1 text-sm font-semibold text-heading">
        There is no object at this path
      </h1>
      <p className="mb-4 text-xs text-muted">
        Which, for an object store, is at least on brand.
      </p>
      <Link to="/">
        <Button variant="primary" size="sm">Back to buckets</Button>
      </Link>
    </Panel>
  );
}
