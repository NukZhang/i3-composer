FROM eclipse-temurin:21-jre
WORKDIR /app
COPY backend/target/@@slug@@-0.1.0.jar service.jar
USER 10001
ENV ADDR=0.0.0.0:8080
EXPOSE 8080
ENTRYPOINT ["java","-jar","service.jar"]
