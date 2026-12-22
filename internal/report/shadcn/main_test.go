package main

import (
	"slices"
	"testing"
)

// A cva()'s base and values, a part's several strings joined, what @apply can't take gone; a part without classes is
// none.
func TestUtilities(t *testing.T) {
	got := utilities(`const tabsListVariants = cva(
  "inline-flex p-[3px]",
  {
    variants: {
      variant: {
        default: "bg-muted",
        "icon-xs":
          "size-6 [&_svg:not([class*='size-'])]:size-3",
      },
    },
    defaultVariants: {
      variant: "default",
    },
  }
)

function TabsList({ className, variant = "default" }: Props) {
  return (
    <P.TabsList className={cn(tabsListVariants({ variant }), className)} />
  )
}

function TabsTrigger({
  className,
  ...props
}: Props) {
  return (
    <P.TabsTab
      className={cn(
        "cn-menu-target group/tabs-trigger peer relative",
        "after:absolute data-open:animate-in data-[side=top]:slide-in-from-bottom-2 animate-pulse",
        className
      )}
    />
  )
}

function Tabs({ ...props }: Props) {
  return <P.Tabs side="start" {...props} />
}
`)
	want := []string{
		"@utility cn-tabs-list { @apply inline-flex p-[3px]; }",
		"@utility cn-tabs-list-variant-default { @apply bg-muted; }",
		"@utility cn-tabs-list-variant-icon-xs { @apply size-6 [&_svg:not([class*='size-'])]:size-3; }",
		"@utility cn-tabs-trigger { @apply relative after:absolute animate-pulse; }",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}
