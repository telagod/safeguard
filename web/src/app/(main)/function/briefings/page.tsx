import { Suspense } from "react";

import { ResultsWorkbench } from "@/components/results-workbench";

export default function BriefingsPage() {
  return (
    <Suspense>
      <ResultsWorkbench />
    </Suspense>
  );
}
