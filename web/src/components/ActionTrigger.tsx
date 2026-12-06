import { createContext, forwardRef, useContext, type ReactNode } from 'react'
import { Button, type ButtonProps } from 'antd'

// How a trigger inside the report action bar draws itself. Outside the bar (the context's default) a
// trigger is an ordinary labelled button, so a component that offers one keeps working anywhere else.
export const ActionBarContext = createContext<{ bar: boolean; iconOnly: boolean }>({ bar: false, iconOnly: false })

type Props = Omit<ButtonProps, 'children'> & {
  /** The action's name: the button's text, or its accessible name and tooltip when it is an icon. */
  label: string
  /** Drawn after the label (a caret); dropped with the label. */
  suffix?: ReactNode
  /** Always an icon, whatever the bar says (reading settings). */
  iconOnly?: boolean
}

/**
 * The button that opens a report action (Share, Export, Reading settings, More). Only the trigger reads
 * the bar's context, so the buttons inside the popover or menu it opens keep their own look. It forwards
 * its ref and props because Popover and Dropdown attach their handlers to their child.
 */
const ActionTrigger = forwardRef<HTMLButtonElement, Props>(function ActionTrigger({ label, suffix, iconOnly, ...rest }, ref) {
  const { bar, iconOnly: barIconOnly } = useContext(ActionBarContext)
  const icon = iconOnly || barIconOnly
  const look: ButtonProps = bar ? { color: 'default', variant: 'text' } : {}
  if (icon) return <Button ref={ref} {...look} {...rest} aria-label={label} title={label} />
  return (
    <Button ref={ref} {...look} {...rest}>
      {label}
      {suffix}
    </Button>
  )
})

export default ActionTrigger
