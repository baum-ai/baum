## The type: sequence

2 to 4 `actors` (each at most 24 characters) and up to 10 `steps` in
order, each from one actor to another (`from` and `to` index `actors` from 0)
with a short `text` (at most 80 characters), a `tone` and `reply`: true
when the step answers an earlier one (a response, an acknowledgement,
"ready"), drawn dashed, else null. A step from an actor to itself is a
check or note on it.

`change` marks what this pull request does to a step: `added` for a step
it adds, `changed` for one it changes, null for one it leaves as it was.
A `changed` step's `was` is its text before (at most 80 characters, so the
page can show the prior message below it), else null. Mark only steps the diff
actually adds or changes, and keep `tone` for what a step means (`good`,
`bad`, `muted`): an added refusal is `change: "added"` with `tone: "bad"`.
Don't use the `new` tone in a sequence. Use it for a protocol, a handshake or a
request that crosses processes.

The page already draws sender, receiver, order and direction. Give actors
short, distinct role names. Let each message say what crosses that boundary
("Send the one-time code", "Return the signed ticket"). Omit the sender
and receiver from the label unless needed for clarity. Include a self-check
only if it explains the next message. Trace a real exchange through to
one result. Keep mutually exclusive replies out of a single transcript.
Show the check that accepts a request on the actor that runs it. If a
sender checks before sending, place that check before the arrow. Verify
what the receiver waits for and what starts in the background. A rejected
case may merit a caption if no other tile explains it. Keep units and
inclusive limits the same in every message and in the caption.

In the overview, show one trip from trigger to result, usually four to
six messages. A section can zoom in on the retry or failure. Include
the step that makes a retry possible and what happens when it runs out.
