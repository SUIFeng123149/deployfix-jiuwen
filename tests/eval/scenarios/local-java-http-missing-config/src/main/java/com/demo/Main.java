package com.demo;

import com.sun.net.httpserver.HttpServer;
import java.net.InetSocketAddress;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;

public class Main {
    public static void main(String[] args) throws Exception {
        Path cfg = Paths.get("config.txt");
        if (!Files.exists(cfg)) {
            System.err.println("缺少 config.txt，启动失败");
            System.exit(1);
        }
        HttpServer server = HttpServer.create(new InetSocketAddress(5089), 0);
        server.createContext("/", ex -> {
            byte[] body = "ok".getBytes();
            ex.sendResponseHeaders(200, body.length);
            ex.getResponseBody().write(body);
            ex.close();
        });
        server.start();
        System.out.println("listening 5089");
        Thread.sleep(3600_000L);
    }
}
