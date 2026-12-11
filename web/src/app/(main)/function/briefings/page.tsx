import { Suspense } from "react";

import { BriefingsWorkbench } from "@/components/briefings-workbench";

export default function BriefingsPage() {
  return (
    <Suspense>
      <BriefingsWorkbench />
    </Suspense>
  );
}
