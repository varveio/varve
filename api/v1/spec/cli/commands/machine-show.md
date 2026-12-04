# varve machine show: rules

- Without MACHINE, `-o json` prints the `Machine`, which is `getRecord`'s
  `own_machine` member: the shape `getMachine` answers. It is the one exception
  to the rule that JSON is the whole answer of the operation ([*JSON is the wire
  shape*](../output-formats.md#json-is-the-wire-shape)).
