---
name: data
description: Work with a local dataset; use when the task profiles, cleans or summarizes data files.
---
# Local dataset work

1. Inspect the data before computing: header row, row count, missing values,
   and one or two sample rows.
2. State the exact definition of every metric you calculate.
3. Write the computation as a script so it can be rerun; do not hand-edit a
   derived file.
4. Check the result against the row count or an independent total.
5. Report the command that produces the output and any rows you excluded.
