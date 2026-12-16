CREATE TABLE IF NOT EXISTS [[.Table]] (
[[range .Columns]]  [[.Name]] [[sqlType .Type]] NOT NULL[[if eq $.Key .Name]] PRIMARY KEY[[end]],
[[end]]  CHECK ([[.Key]] <> '')
);
