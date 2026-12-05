// Copy of pkg/dsl/testdata/parameter_catalog.golden.json. dslParameterCatalog.parity.test.ts fails when they differ.
import type { DslParameterCatalog } from './dslParameterCatalog'

export const FALLBACK_DSL_PARAMETER_CATALOG: DslParameterCatalog = {
  "types": [
    {
      "type": "file",
      "label": "File",
      "summary": "Reads values from a column of a data source.",
      "data_backed": true
    },
    {
      "type": "list",
      "label": "List",
      "summary": "Uses inline values, or a column of a data source.",
      "data_backed": true
    },
    {
      "type": "random_number",
      "label": "Random number",
      "summary": "Generates a whole number between the minimum and maximum, inclusive.",
      "data_backed": false
    },
    {
      "type": "date_time",
      "label": "Date and time",
      "summary": "Formats the current date and time with a layout, timezone and offset.",
      "data_backed": false
    },
    {
      "type": "timestamp",
      "label": "Timestamp",
      "summary": "Writes the current time as Unix seconds, Unix milliseconds, or an ISO 8601 / RFC 3339 string.",
      "data_backed": false
    },
    {
      "type": "counter",
      "label": "Counter",
      "summary": "Counts from the start value by the step. A unique counter reserves a block of numbers for each virtual user.",
      "data_backed": false
    },
    {
      "type": "current_iteration",
      "label": "Current iteration",
      "summary": "Counts the virtual user's iterations, starting at 1 unless changed.",
      "aliases": [
        "currentiterationnumber"
      ],
      "data_backed": false
    },
    {
      "type": "vuser_id",
      "label": "VUser ID",
      "summary": "The one-based number of the virtual user.",
      "aliases": [
        "userid",
        "vuser",
        "vusernum",
        "vusernumber"
      ],
      "data_backed": false
    },
    {
      "type": "host",
      "label": "Host",
      "summary": "The load generator's host name, or the first override value when one is set.",
      "aliases": [
        "hostname",
        "loadgenerator",
        "loadgeneratorname"
      ],
      "data_backed": false
    },
    {
      "type": "time",
      "label": "Time",
      "summary": "Formats the current time of day with a layout, timezone and offset.",
      "data_backed": false
    },
    {
      "type": "uuid",
      "label": "UUID",
      "summary": "Generates a random UUID each time the parameter refreshes.",
      "data_backed": false
    },
    {
      "type": "random_string",
      "label": "Random string",
      "summary": "Generates a string of the configured length from a character set.",
      "data_backed": false
    }
  ],
  "fields": [
    {
      "name": "name",
      "label": "Name",
      "description": "Parameter name, referenced in the script as {{param.<name>}}.",
      "kind": "string",
      "group": "identity",
      "types": [
        "file",
        "list",
        "random_number",
        "date_time",
        "timestamp",
        "counter",
        "current_iteration",
        "vuser_id",
        "host",
        "time",
        "uuid",
        "random_string"
      ],
      "advanced": false,
      "overridable": false
    },
    {
      "name": "type",
      "label": "Type",
      "description": "How the parameter gets its value. Set when the parameter is created.",
      "kind": "enum",
      "options": [
        "file",
        "list",
        "random_number",
        "date_time",
        "timestamp",
        "counter",
        "current_iteration",
        "vuser_id",
        "host",
        "time",
        "uuid",
        "random_string"
      ],
      "group": "identity",
      "types": [
        "file",
        "list",
        "random_number",
        "date_time",
        "timestamp",
        "counter",
        "current_iteration",
        "vuser_id",
        "host",
        "time",
        "uuid",
        "random_string"
      ],
      "advanced": false,
      "overridable": false
    },
    {
      "name": "update",
      "label": "Update cadence",
      "description": "When the value refreshes: once per virtual user, at the start of each iteration (default), or every time the parameter is used.",
      "kind": "enum",
      "options": [
        "once",
        "each_iteration",
        "each_occurrence"
      ],
      "group": "selection",
      "types": [
        "file",
        "list",
        "random_number",
        "date_time",
        "timestamp",
        "counter",
        "current_iteration",
        "vuser_id",
        "host",
        "time",
        "uuid",
        "random_string"
      ],
      "advanced": false,
      "overridable": true
    },
    {
      "name": "data_source",
      "label": "Data source",
      "description": "Data source that supplies the values.",
      "kind": "reference",
      "group": "selection",
      "types": [
        "file",
        "list"
      ],
      "advanced": false,
      "overridable": true
    },
    {
      "name": "column",
      "label": "Column",
      "description": "Column of the data source to read.",
      "kind": "reference",
      "group": "selection",
      "types": [
        "file",
        "list"
      ],
      "advanced": false,
      "overridable": true
    },
    {
      "name": "values",
      "label": "Values",
      "description": "Inline values, one per line. A host parameter uses the first non-blank value instead of the host name. On a file parameter, inline values replace the data source.",
      "kind": "string_list",
      "group": "selection",
      "types": [
        "file",
        "list",
        "host"
      ],
      "advanced": false,
      "overridable": true
    },
    {
      "name": "selection",
      "label": "Selection",
      "description": "How the next value is chosen: in order (default), at random, or unique for each virtual user. A counter supports sequential and unique only.",
      "kind": "enum",
      "options": [
        "sequential",
        "random",
        "unique"
      ],
      "type_options": {
        "counter": [
          "sequential",
          "unique"
        ]
      },
      "group": "selection",
      "types": [
        "file",
        "list",
        "counter"
      ],
      "advanced": false,
      "overridable": true
    },
    {
      "name": "same_line_as",
      "label": "Same row as",
      "description": "Use the row another file or list parameter picked, so related columns stay together. The parameter then follows that row instead of its own selection and update cadence.",
      "kind": "reference",
      "group": "selection",
      "types": [
        "file",
        "list"
      ],
      "advanced": false,
      "overridable": true
    },
    {
      "name": "on_exhaustion",
      "label": "On exhaustion",
      "description": "What happens when the values run out: start again (default), keep the last value, return an empty value, or fail the step.",
      "kind": "enum",
      "options": [
        "wrap",
        "empty",
        "error",
        "last"
      ],
      "group": "selection",
      "types": [
        "file",
        "list",
        "counter",
        "current_iteration"
      ],
      "advanced": false,
      "overridable": true
    },
    {
      "name": "start_row",
      "label": "Start row",
      "description": "First data row to use, counting from 1.",
      "kind": "int",
      "group": "allocation",
      "types": [
        "file",
        "list"
      ],
      "advanced": true,
      "overridable": true
    },
    {
      "name": "block_size",
      "label": "Block size",
      "description": "Rows, or counter numbers, reserved for each virtual user. Unset uses automatic allocation on a unique file or list parameter, or all available rows for sequential or random selection. A unique counter requires a block size.",
      "kind": "int",
      "group": "allocation",
      "types": [
        "file",
        "list",
        "counter"
      ],
      "advanced": false,
      "overridable": true
    },
    {
      "name": "auto_allocate",
      "label": "Allocate blocks automatically",
      "description": "Size each virtual user's unique block from the run's virtual users and iterations. Requires unique selection.",
      "kind": "bool",
      "group": "allocation",
      "types": [
        "file",
        "list"
      ],
      "advanced": false,
      "overridable": true
    },
    {
      "name": "value_for_each_vuser",
      "label": "One row per virtual user",
      "description": "Give each virtual user a single fixed row. Ignored when a block size is set.",
      "kind": "bool",
      "group": "allocation",
      "types": [
        "file",
        "list"
      ],
      "advanced": true,
      "overridable": true
    },
    {
      "name": "min",
      "label": "Minimum",
      "description": "Lowest number generated, inclusive.",
      "kind": "int",
      "group": "generation",
      "types": [
        "random_number"
      ],
      "advanced": false,
      "overridable": true
    },
    {
      "name": "max",
      "label": "Maximum",
      "description": "Highest number generated, inclusive.",
      "kind": "int",
      "group": "generation",
      "types": [
        "random_number"
      ],
      "advanced": false,
      "overridable": true
    },
    {
      "name": "start",
      "label": "Start",
      "description": "First value. A current iteration parameter starts at 1 when this is unset.",
      "kind": "int",
      "group": "generation",
      "types": [
        "counter",
        "current_iteration"
      ],
      "advanced": false,
      "overridable": true
    },
    {
      "name": "end",
      "label": "End",
      "description": "Last value before the on-exhaustion rule applies. Unset means no limit. Not allowed on a unique counter.",
      "kind": "int",
      "group": "generation",
      "types": [
        "counter",
        "current_iteration"
      ],
      "advanced": false,
      "overridable": true
    },
    {
      "name": "step",
      "label": "Step",
      "description": "Amount added each time. A counter needs a non-zero step and a unique counter needs 1. A current iteration parameter uses 1 when this is unset.",
      "kind": "int",
      "group": "generation",
      "types": [
        "counter",
        "current_iteration"
      ],
      "advanced": false,
      "overridable": true
    },
    {
      "name": "length",
      "label": "Length",
      "description": "Number of characters to generate.",
      "kind": "int",
      "group": "generation",
      "types": [
        "random_string"
      ],
      "advanced": false,
      "overridable": true
    },
    {
      "name": "charset",
      "label": "Character set",
      "description": "Characters to draw from. Letters and digits are used when unset.",
      "kind": "string",
      "group": "generation",
      "types": [
        "random_string"
      ],
      "advanced": false,
      "overridable": true
    },
    {
      "name": "seed",
      "label": "Seed",
      "description": "Fixed seed so random values repeat from run to run. Unset uses a different seed each run.",
      "kind": "optional_int64",
      "group": "generation",
      "types": [
        "file",
        "list",
        "random_number",
        "random_string"
      ],
      "advanced": true,
      "overridable": true
    },
    {
      "name": "format",
      "label": "Format",
      "description": "Output format. Timestamp: a named format. Date and time, Time: a layout in the selected format syntax. UUID: uppercase, or unset for lowercase.",
      "kind": "string",
      "type_options": {
        "timestamp": [
          "unix",
          "unix_ms",
          "iso8601",
          "rfc3339",
          "rfc3339_nano"
        ],
        "uuid": [
          "uppercase"
        ]
      },
      "group": "format",
      "types": [
        "date_time",
        "time",
        "timestamp",
        "uuid"
      ],
      "advanced": false,
      "overridable": true
    },
    {
      "name": "format_dialect",
      "label": "Format syntax",
      "description": "How the format is read: a Go layout when unset, a LoadRunner strftime pattern, or a Java SimpleDateFormat pattern (Date and time only).",
      "kind": "enum",
      "options": [
        "loadrunner_strftime",
        "java_simple_date_format"
      ],
      "type_options": {
        "time": [
          "loadrunner_strftime"
        ]
      },
      "group": "format",
      "types": [
        "date_time",
        "time"
      ],
      "advanced": true,
      "overridable": true
    },
    {
      "name": "timezone",
      "label": "Timezone",
      "description": "IANA timezone such as UTC or America/New_York. The load generator's local time is used when unset.",
      "kind": "string",
      "group": "format",
      "types": [
        "date_time",
        "time",
        "timestamp"
      ],
      "advanced": false,
      "overridable": true
    },
    {
      "name": "offset_seconds",
      "label": "Offset seconds",
      "description": "Seconds added to the current time. Negative values go back in time.",
      "kind": "int",
      "group": "format",
      "types": [
        "date_time",
        "time",
        "timestamp"
      ],
      "advanced": true,
      "overridable": true
    },
    {
      "name": "pad_width",
      "label": "Pad width",
      "description": "Minimum number of characters. Shorter numbers are padded on the left. Unset means no padding.",
      "kind": "int",
      "group": "format",
      "types": [
        "random_number",
        "counter",
        "current_iteration",
        "vuser_id"
      ],
      "advanced": false,
      "overridable": true
    },
    {
      "name": "pad_char",
      "label": "Pad character",
      "description": "Single character used for padding. 0 is used when unset.",
      "kind": "string",
      "group": "format",
      "types": [
        "random_number",
        "counter",
        "current_iteration",
        "vuser_id"
      ],
      "advanced": true,
      "overridable": true
    },
    {
      "name": "scope",
      "label": "Scope",
      "description": "Set by the importer. Where an imported counter or random number keeps its sequence: for each virtual user, or shared across the source engine.",
      "kind": "enum",
      "options": [
        "vuser",
        "source_engine"
      ],
      "group": "source_owned",
      "types": [
        "counter",
        "random_number"
      ],
      "advanced": false,
      "overridable": false
    },
    {
      "name": "scope_id",
      "label": "Scope ID",
      "description": "Set by the importer. Identity of the source element this parameter came from.",
      "kind": "string",
      "group": "source_owned",
      "types": [
        "counter",
        "random_number"
      ],
      "advanced": false,
      "overridable": false
    },
    {
      "name": "random_algorithm",
      "label": "Random algorithm",
      "description": "Set by the importer. Reproduces the source tool's random number sequence.",
      "kind": "enum",
      "options": [
        "java48"
      ],
      "group": "source_owned",
      "types": [
        "random_number"
      ],
      "advanced": false,
      "overridable": false
    }
  ],
  "data_source_fields": [
    {
      "name": "name",
      "label": "Name",
      "description": "Name that parameters and {{data.<name>.<column>}} references use. Unique, matched without regard to case.",
      "kind": "string",
      "types": [
        "csv",
        "dat",
        "jsonl",
        "file",
        "data_pool",
        "live_table"
      ],
      "group": "identity"
    },
    {
      "name": "type",
      "label": "Type",
      "description": "csv and dat hold delimited rows, jsonl holds one JSON object per line, file is a single asset referenced as {{file.<name>}}, data_pool links a project data pool, and live_table links a live table.",
      "kind": "enum",
      "options": [
        "csv",
        "dat",
        "jsonl",
        "file",
        "data_pool",
        "live_table"
      ],
      "types": [
        "csv",
        "dat",
        "jsonl",
        "file",
        "data_pool",
        "live_table"
      ],
      "group": "identity"
    },
    {
      "name": "pool_id",
      "label": "Data pool",
      "description": "The project data pool a data_pool dataset reads, or that seeds a live_table. Blank means the link must be chosen again.",
      "kind": "string",
      "types": [
        "data_pool",
        "live_table"
      ],
      "group": "content"
    },
    {
      "name": "pool_name",
      "label": "Data pool name",
      "description": "The data pool's name when the link was last saved. Shown with the link, and kept when the link must be chosen again.",
      "kind": "string",
      "types": [
        "data_pool",
        "live_table"
      ],
      "group": "content"
    },
    {
      "name": "live_table",
      "label": "Live table",
      "description": "For live_table: how the table is provided.",
      "kind": "object",
      "types": [
        "live_table"
      ],
      "group": "content"
    },
    {
      "name": "inline_data",
      "label": "Inline data",
      "description": "The data itself, stored in the script.",
      "kind": "string",
      "types": [
        "csv",
        "dat",
        "jsonl",
        "file"
      ],
      "group": "content"
    },
    {
      "name": "path",
      "label": "Path",
      "description": "File path on the load generator, used when no inline data is stored.",
      "kind": "string",
      "types": [
        "csv",
        "dat",
        "jsonl",
        "file"
      ],
      "group": "content"
    },
    {
      "name": "storage_ref",
      "label": "Storage reference",
      "description": "Reference to a governed asset uploaded to the controller.",
      "kind": "string",
      "types": [
        "csv",
        "dat",
        "jsonl",
        "file"
      ],
      "group": "content"
    },
    {
      "name": "encoding",
      "label": "Encoding",
      "description": "How the inline data of a file source is stored: text (default) or base64.",
      "kind": "enum",
      "options": [
        "text",
        "base64"
      ],
      "types": [
        "file"
      ],
      "group": "content"
    },
    {
      "name": "file_name",
      "label": "File name",
      "description": "Original file name, sent as the upload file name.",
      "kind": "string",
      "types": [
        "file"
      ],
      "group": "content"
    },
    {
      "name": "content_type",
      "label": "Content type",
      "description": "Media type sent with the file.",
      "kind": "string",
      "types": [
        "file"
      ],
      "group": "content"
    },
    {
      "name": "strategy",
      "label": "Row strategy",
      "description": "How {{data.*}} references pick the next row: sequential (default), random, unique or pop. File and list parameters use their own selection instead.",
      "kind": "enum",
      "options": [
        "sequential",
        "random",
        "unique",
        "pop"
      ],
      "types": [
        "csv",
        "dat",
        "jsonl",
        "data_pool"
      ],
      "group": "parsing"
    },
    {
      "name": "delimiter",
      "label": "Delimiter",
      "description": "Column separator: auto, comma, tab, or a single character. Unset detects it from the data.",
      "kind": "string",
      "types": [
        "csv",
        "dat"
      ],
      "group": "parsing"
    },
    {
      "name": "first_row_header",
      "label": "First row is a header",
      "description": "The first row holds the column names. When off, the names come from Columns, or are col_1, col_2 and so on.",
      "kind": "bool",
      "types": [
        "csv",
        "dat"
      ],
      "group": "parsing"
    },
    {
      "name": "columns",
      "label": "Columns",
      "description": "Column names when the first row is not a header. For jsonl, the columns to expose. For data_pool, the pool's columns when last saved; for live_table, the table's columns.",
      "kind": "string_list",
      "types": [
        "csv",
        "dat",
        "jsonl",
        "data_pool",
        "live_table"
      ],
      "group": "parsing"
    },
    {
      "name": "column_row_counts",
      "label": "Column row counts",
      "description": "For csv and dat: optional row count for each column when columns in one file have different lengths. File parameters iterate each column up to its count; row-wide {{data.*}} and for_each reads return empty strings past a shorter column's count.",
      "kind": "int_map",
      "types": [
        "csv",
        "dat"
      ],
      "group": "parsing"
    },
    {
      "name": "fields",
      "label": "Fields",
      "description": "For jsonl: maps a column name to a JSON path or top-level key.",
      "kind": "string_map",
      "types": [
        "jsonl"
      ],
      "group": "parsing"
    },
    {
      "name": "staged_asset",
      "label": "Staged asset",
      "description": "Internal. Set by the controller when it stages data for distributed generators. Never authored.",
      "kind": "string",
      "types": [
        "csv",
        "dat",
        "jsonl",
        "file"
      ],
      "group": "source_owned"
    }
  ]
}
