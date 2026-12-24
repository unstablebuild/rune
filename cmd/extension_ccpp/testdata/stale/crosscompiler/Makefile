# Firmware built with a cross compiler whose SDK headers clangd does not
# know where to find.
CC = arm-none-eabi-gcc

firmware.elf: main.c
	$(CC) -o $@ main.c
