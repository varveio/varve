# varve version: rules

- With `-o tsv` the command prints the header row and one row. Its columns are
  the members of its `-o json` ([*JSON is the wire shape*](../output-formats.md#json-is-the-wire-shape)), in
  this order: `version`, `commit` and `built_at`, each value as JSON has it
  ([*Encode a TSV value*](../output-columns.md#encode-a-tsv-value))
