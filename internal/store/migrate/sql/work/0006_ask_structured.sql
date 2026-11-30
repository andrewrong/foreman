-- D-134 5: the structured owner question. category is A-F (NULL for rows made
-- before this migration, which display as before); content is the JSON of
-- {title, situation, facts, inferred}. Option effects live in options.
ALTER TABLE asks ADD COLUMN category TEXT CHECK (category IS NULL OR category IN ('A', 'B', 'C', 'D', 'E', 'F'));
ALTER TABLE asks ADD COLUMN content TEXT CHECK (content IS NULL OR json_valid(content));
