import type { ReactNode } from "react";

export default function AuthLayout({ children }: { readonly children: ReactNode }) {
  return (
    <main className="flex min-h-dvh justify-center bg-muted/25 px-5 py-8 sm:px-8">
      <div className="my-auto w-full max-w-md space-y-6 sm:rounded-xl sm:border sm:bg-card sm:p-8">
        <div className="flex items-center gap-2.5">
          <picture className="contents">
            <source srcSet="/logo.webp" type="image/webp" />
            <img src="/logo.png" alt="" width={36} height={36} />
          </picture>
          <span className="text-base font-semibold tracking-tight">SAFEGUARD</span>
        </div>
        {children}
      </div>
    </main>
  );
}
