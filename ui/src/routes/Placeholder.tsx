// A placeholder screen for routes whose work package has not landed yet (PLAN.md §8.1, §15.3).

/** Props of {@link Placeholder}. */
export interface PlaceholderProps {
  title: string
  purpose: string
  owner: string
}

/** A titled empty page naming the WP that will build it. */
export function Placeholder({ title, purpose, owner }: PlaceholderProps) {
  return (
    <section aria-labelledby="page-title" className="mx-auto w-full max-w-3xl p-6">
      <h1 id="page-title" className="font-heading text-xl font-semibold">
        {title}
      </h1>
      <p className="mt-2 text-muted-foreground">{purpose}</p>
      <p className="mt-4 text-sm text-muted-foreground">Not built yet: work package {owner}.</p>
    </section>
  )
}
