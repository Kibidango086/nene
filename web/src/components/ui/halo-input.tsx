import { forwardRef, useId, type ComponentProps, type ReactNode } from "react"
import { Input as InputPrimitive } from "@base-ui/react/input"
import { cn } from "@/lib/utils"

export type HaloInputProps = Omit<ComponentProps<typeof InputPrimitive>, "size"> & {
  translucent?: boolean
  invalid?: boolean
  leadingSlot?: ReactNode
  trailingSlot?: ReactNode
  shellClassName?: string
  innerRowClassName?: string
}

export const HaloInput = forwardRef<HTMLInputElement, HaloInputProps>(
  function HaloInput(
    { className, translucent, invalid, leadingSlot, trailingSlot, shellClassName, innerRowClassName, id: idProp, "aria-invalid": ariaInvalid, ...inputProps },
    ref
  ) {
    const uid = useId()
    const id = idProp ?? uid
    const isInvalid = Boolean(invalid) || ariaInvalid === true || ariaInvalid === "true"
    return (
      <div
        className={cn(
          "flex h-[34px] w-full items-center gap-2 rounded-[7px] border border-input bg-transparent px-2.5 text-[13px] transition-[border-color,box-shadow] duration-150 focus-within:border-foreground/35 focus-within:ring-2 focus-within:ring-ring/15",
          isInvalid && "border-destructive/60",
          shellClassName
        )}
        data-slot="halo-input-shell"
      >
        {leadingSlot ? (
          <span className="flex shrink-0 items-center text-muted-foreground [&_svg]:size-3.5">{leadingSlot}</span>
        ) : null}
        <InputPrimitive
          aria-invalid={isInvalid || undefined}
          className={cn("min-h-0 min-w-0 flex-1 border-0 bg-transparent px-0 py-0 text-[13px] text-foreground shadow-none outline-none placeholder:text-muted-foreground focus-visible:ring-0 disabled:opacity-50", className)}
          id={id}
          ref={ref}
          {...inputProps}
        />
        {trailingSlot ? (
          <span className="flex shrink-0 items-center text-muted-foreground [&_svg]:size-3.5">{trailingSlot}</span>
        ) : null}
      </div>
    )
  }
)

export type HaloTextareaProps = Omit<ComponentProps<"textarea">, "size"> & {
  translucent?: boolean
  invalid?: boolean
  shellClassName?: string
  innerClassName?: string
}

export const HaloTextarea = forwardRef<HTMLTextAreaElement, HaloTextareaProps>(
  function HaloTextarea(
    { className, translucent, invalid, shellClassName, innerClassName, id: idProp, rows = 4, "aria-invalid": ariaInvalid, ...textareaProps },
    ref
  ) {
    const uid = useId()
    const id = idProp ?? uid
    const isInvalid = Boolean(invalid) || ariaInvalid === true || ariaInvalid === "true"
    return (
      <div className={cn("w-full", shellClassName)} data-slot="halo-textarea-shell">
        <textarea
          aria-invalid={isInvalid || undefined}
          className={cn("field-sizing-content w-full resize-none bg-transparent outline-none placeholder:text-muted-foreground focus-visible:ring-0 disabled:opacity-50", innerClassName, className)}
          data-slot="animated-textarea"
          id={id}
          ref={ref}
          rows={rows}
          {...textareaProps}
        />
      </div>
    )
  }
)

HaloInput.displayName = "HaloInput"
HaloTextarea.displayName = "HaloTextarea"
