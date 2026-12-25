# varve machine show: rules

- Without MACHINE, `-o json` prints the `Machine`, which is `getRecord`'s
  `own_machine` member: the shape `getMachine` answers. It is the one exception
  to the rule that JSON is the whole answer of the operation ([*JSON is the wire
  shape*](../output-formats.md#json-is-the-wire-shape)).
- Through an endpoint, when `VARVE_MACHINE` names another machine than the
  server's own, the command shows that machine as the `getMachine` that read it
  answered it, and reads it no more
  ([*The machine a command runs on*](../one-command-one-operation.md#the-machine-a-command-runs-on)).
  When the variable names the server's own machine, the command shows
  `own_machine` of the `getRecord` that learned it, and reads the record no more.
