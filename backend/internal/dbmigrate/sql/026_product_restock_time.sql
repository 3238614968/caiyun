-- Catalog hint only: never change the times of an existing task.
DELIMITER $$

DROP PROCEDURE IF EXISTS `AddProductRestockTime`$$
CREATE PROCEDURE `AddProductRestockTime`()
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = DATABASE()
          AND table_name = 'products'
          AND column_name = 'restock_time'
    ) THEN
        ALTER TABLE `products` ADD COLUMN `restock_time` VARCHAR(5) NOT NULL DEFAULT ''
            COMMENT '参考开抢时间（北京时间 HH:mm），空值表示未知';
    END IF;
END$$

DELIMITER ;

CALL AddProductRestockTime();
DROP PROCEDURE IF EXISTS `AddProductRestockTime`;
