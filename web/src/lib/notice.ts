"use client"
import { showPolishedToast, type RimVariant } from "@/components/ui/halo-toast"
export function notify(title: string, description?: string, variant: RimVariant = "default") {
  showPolishedToast({ title, description, rimVariant: variant })
}
export function notifyError(title: string, description?: string) {
  showPolishedToast({ title, description, rimVariant: "destructive" })
}
